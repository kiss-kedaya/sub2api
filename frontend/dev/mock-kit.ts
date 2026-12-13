import type { PaginatedResponse, UsageLog } from '../src/types'

export const MIN_MS = 60_000
export const HOUR_MS = 3_600_000
export const DAY_MS = 86_400_000

export class PreviewError extends Error {
  constructor(
    public status: number,
    message: string,
    public reason?: string,
    public metadata?: Record<string, unknown>,
  ) {
    super(message)
  }
}

export function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T
}

export function roundNum(value: number, digits = 4): number {
  return Number(value.toFixed(digits))
}

export function createClock(now: Date) {
  const base = now.getTime()
  const at = (offsetMs: number) => new Date(base + offsetMs).toISOString()
  return {
    at,
    iso: () => new Date(base).toISOString(),
    minsAgo: (m: number) => at(-m * MIN_MS),
    hoursAgo: (h: number) => at(-h * HOUR_MS),
    daysAgo: (d: number) => at(-d * DAY_MS),
  }
}

export function parseStrictPageInt(value: string | null, fallback: number, max: number): number {
  if (value === null || value === '') return fallback
  const n = Number(value)
  if (!Number.isSafeInteger(n) || n < 1 || n > max) {
    throw new PreviewError(400, '无效的分页参数')
  }
  return n
}

export function paginate<T>(
  items: T[],
  query: URLSearchParams,
  options: {
    strict?: boolean
    maxPageSize?: number
    minPages?: number
    cloneItems?: boolean
  } = {},
): PaginatedResponse<T> {
  const maxPageSize = options.maxPageSize ?? 100
  const page = options.strict
    ? parseStrictPageInt(query.get('page'), 1, 1_000_000)
    : Math.max(1, Number(query.get('page') || 1) || 1)
  const pageSize = options.strict
    ? parseStrictPageInt(query.get('page_size'), 20, maxPageSize)
    : Math.min(maxPageSize, Math.max(1, Number(query.get('page_size') || 20) || 20))
  const sliced = items.slice((page - 1) * pageSize, page * pageSize)
  const totalPages = Math.ceil(items.length / pageSize)
  return {
    items: options.cloneItems ? clone(sliced) : sliced,
    total: items.length,
    page,
    page_size: pageSize,
    pages: options.minPages ? Math.max(options.minPages, totalPages) : totalPages,
  }
}

export function paginateStrict<T>(
  items: T[],
  query: URLSearchParams,
  maxPageSize = 100,
): PaginatedResponse<T> {
  return paginate(items, query, { strict: true, maxPageSize })
}

export function paginateClamped<T>(
  items: T[],
  query: URLSearchParams,
  cloneItems = false,
): PaginatedResponse<T> {
  return paginate(items, query, { strict: false, maxPageSize: 100, minPages: 1, cloneItems })
}

export function sortByQuery<T extends object>(
  items: T[],
  query: URLSearchParams,
  allowed: string[],
  fallback: string,
): T[] {
  const key = query.get('sort_by') || fallback
  if (!allowed.includes(key)) throw new PreviewError(400, '演示不支持此排序字段')
  const direction = query.get('sort_order') === 'asc' ? 1 : -1
  return [...items].sort((a, b) => {
    const left = a[key as keyof T] ?? ''
    const right = b[key as keyof T] ?? ''
    return (left < right ? -1 : left > right ? 1 : 0) * direction
  })
}

export function prioritizeExactId<T extends { id: number }>(
  items: T[],
  exactId: number | null,
): T[] {
  if (exactId === null) return items
  const idx = items.findIndex((item) => item.id === exactId)
  if (idx <= 0) return items
  return [items[idx], ...items.slice(0, idx), ...items.slice(idx + 1)]
}

export function queryTrim(query: URLSearchParams, key: string): string {
  return (query.get(key) || '').trim()
}

export function queryLower(query: URLSearchParams, key: string): string {
  return queryTrim(query, key).toLowerCase()
}

export function queryPositiveInt(query: URLSearchParams, key: string): number {
  const n = Number(query.get(key) || 0)
  return Number.isSafeInteger(n) && n > 0 ? n : 0
}

export function bodyTrim(body: Record<string, unknown>, key: string): string {
  return typeof body[key] === 'string' ? (body[key] as string).trim() : ''
}

export function findOr404<T>(
  items: T[],
  predicate: (item: T) => boolean,
  message: string,
  reason?: string,
): T {
  const found = items.find(predicate)
  if (!found) throw new PreviewError(404, message, reason)
  return found
}

export function findIndexOr404<T>(
  items: T[],
  predicate: (item: T) => boolean,
  message: string,
  reason?: string,
): number {
  const idx = items.findIndex(predicate)
  if (idx < 0) throw new PreviewError(404, message, reason)
  return idx
}

export function matchesSearch(needle: string, ...fields: unknown[]): boolean {
  if (!needle) return true
  return fields.some((field) => field != null && String(field).toLowerCase().includes(needle))
}

export function filterList<T>(
  items: T[],
  query: URLSearchParams,
  spec: {
    searchKey?: string
    searchFields?: (item: T) => unknown[]
    exact?: Record<string, (item: T) => unknown>
    exactInt?: Record<string, (item: T) => number | null | undefined>
    extra?: (item: T) => boolean
  },
): T[] {
  const needle = spec.searchFields ? queryLower(query, spec.searchKey ?? 'search') : ''
  const exactChecks: Array<[string, (item: T) => unknown]> = []
  if (spec.exact) {
    for (const [key, getter] of Object.entries(spec.exact)) {
      const val = queryTrim(query, key)
      if (val) exactChecks.push([val, getter])
    }
  }
  const intChecks: Array<[number, (item: T) => number | null | undefined]> = []
  if (spec.exactInt) {
    for (const [key, getter] of Object.entries(spec.exactInt)) {
      const val = queryPositiveInt(query, key)
      if (val > 0) intChecks.push([val, getter])
    }
  }
  return items.filter((item) => {
    if (needle && spec.searchFields && !matchesSearch(needle, ...spec.searchFields(item))) {
      return false
    }
    for (const [expected, getter] of exactChecks) {
      if (String(getter(item) ?? '') !== expected) return false
    }
    for (const [expected, getter] of intChecks) {
      if (Number(getter(item) ?? 0) !== expected) return false
    }
    if (spec.extra && !spec.extra(item)) return false
    return true
  })
}

export interface BatchResultPayload {
  total: number
  success_count: number
  failed_count: number
  success_ids: number[]
  failed_items: Array<{ id: number; error: string }>
}

export function parseBatchIds(
  raw: unknown,
  options: {
    maxIds?: number
    emptyMessage?: string
    emptyReason?: string
    maxMessage?: string
    maxReason?: string
  } = {},
): number[] {
  const maxIds = options.maxIds ?? 100
  const ids = Array.isArray(raw)
    ? Array.from(new Set(raw.map(Number).filter((n) => Number.isInteger(n) && n > 0)))
    : []
  if (ids.length === 0) {
    throw new PreviewError(
      400,
      options.emptyMessage ?? 'ids 不能为空',
      options.emptyReason ?? 'SUBSITE_BATCH_EMPTY',
    )
  }
  if (ids.length > maxIds) {
    throw new PreviewError(
      400,
      options.maxMessage ?? `单次批量操作最多支持 ${maxIds} 条`,
      options.maxReason ?? 'SUBSITE_BATCH_LIMIT_EXCEEDED',
    )
  }
  return ids
}

export function runBatch(
  ids: number[],
  handler: (id: number) => string | void,
): BatchResultPayload {
  const successIds: number[] = []
  const failedItems: Array<{ id: number; error: string }> = []
  for (const id of ids) {
    try {
      const err = handler(id)
      if (typeof err === 'string' && err) {
        failedItems.push({ id, error: err })
      } else {
        successIds.push(id)
      }
    } catch (e) {
      failedItems.push({ id, error: e instanceof Error ? e.message : String(e) })
    }
  }
  return {
    total: ids.length,
    success_count: successIds.length,
    failed_count: failedItems.length,
    success_ids: successIds,
    failed_items: failedItems,
  }
}

export function dateLabel(
  timestamp: string,
  timezone: string,
  hourly = false,
  seconds = false,
): string {
  const parts = new Intl.DateTimeFormat('en-CA', {
    timeZone: timezone,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    ...(hourly || seconds ? { hour: '2-digit', hourCycle: 'h23' as const } : {}),
    ...(seconds ? ({ minute: '2-digit', second: '2-digit' } as const) : {}),
  }).formatToParts(new Date(timestamp))
  const value = (type: string) => parts.find((part) => part.type === type)?.value
  const day = `${value('year')}-${value('month')}-${value('day')}`
  return seconds
    ? `${day}T${value('hour')}:${value('minute')}:${value('second')}`
    : `${day}${hourly ? ` ${value('hour')}:00` : ''}`
}

export function summarizeUsage(rows: UsageLog[]) {
  const total = (
    field:
      | 'input_tokens'
      | 'output_tokens'
      | 'cache_creation_tokens'
      | 'cache_read_tokens'
      | 'total_cost'
      | 'actual_cost',
  ) => rows.reduce((sum, row) => sum + row[field], 0)
  const input = total('input_tokens')
  const output = total('output_tokens')
  const creation = total('cache_creation_tokens')
  const read = total('cache_read_tokens')
  return {
    total_requests: rows.length,
    total_input_tokens: input,
    total_output_tokens: output,
    total_cache_creation_tokens: creation,
    total_cache_read_tokens: read,
    total_cache_tokens: creation + read,
    total_tokens: input + output + creation + read,
    total_cost: total('total_cost'),
    total_actual_cost: total('actual_cost'),
    average_duration_ms: rows.length
      ? rows.reduce((sum, row) => sum + (row.duration_ms ?? 0), 0) / rows.length
      : 0,
  }
}

export function chartSummary(rows: UsageLog[]) {
  const s = summarizeUsage(rows)
  return {
    requests: s.total_requests,
    input_tokens: s.total_input_tokens,
    output_tokens: s.total_output_tokens,
    cache_creation_tokens: s.total_cache_creation_tokens,
    cache_read_tokens: s.total_cache_read_tokens,
    total_tokens: s.total_tokens,
    cost: s.total_cost,
    actual_cost: s.total_actual_cost,
  }
}

export function groupBuckets<T extends UsageLog>(rows: T[], key: (row: T) => string) {
  const result = new Map<string, T[]>()
  for (const row of rows) {
    const label = key(row)
    const bucket = result.get(label) ?? []
    bucket.push(row)
    result.set(label, bucket)
  }
  return [...result]
}

// ==================== SSRF Public Outbound Target Guard ====================
function parseIPv4Literal(host: string): number | null {
  const parts = host.split('.')
  if (parts.length < 1 || parts.length > 4 || parts.some((p) => !p)) return null
  const nums: number[] = []
  for (const part of parts) {
    let parsed: number
    if (/^0x[0-9a-f]+$/i.test(part)) parsed = Number.parseInt(part.slice(2), 16)
    else if (/^0[0-7]+$/.test(part)) parsed = Number.parseInt(part.slice(1), 8)
    else if (/^(?:0|[1-9][0-9]*)$/.test(part)) parsed = Number.parseInt(part, 10)
    else return null
    if (!Number.isFinite(parsed) || parsed < 0) return null
    nums.push(parsed)
  }
  if (nums.length === 1) return nums[0] <= 0xffffffff ? nums[0] >>> 0 : -1
  if (nums.length === 2) {
    return nums[0] <= 0xff && nums[1] <= 0xffffff ? ((nums[0] << 24) | nums[1]) >>> 0 : -1
  }
  if (nums.length === 3) {
    return nums[0] <= 0xff && nums[1] <= 0xff && nums[2] <= 0xffff
      ? ((nums[0] << 24) | (nums[1] << 16) | nums[2]) >>> 0
      : -1
  }
  return nums.every((n) => n <= 0xff)
    ? ((nums[0] << 24) | (nums[1] << 16) | (nums[2] << 8) | nums[3]) >>> 0
    : -1
}

function isDisallowedIPv4Int(ip: number): boolean {
  if (ip < 0) return true
  const a = (ip >>> 24) & 0xff
  const b = (ip >>> 16) & 0xff
  return (
    a === 0 ||
    a === 10 ||
    a === 127 ||
    (a === 100 && b >= 64 && b <= 127) ||
    (a === 169 && b === 254) ||
    (a === 172 && b >= 16 && b <= 31) ||
    (a === 192 && (b === 168 || b === 0)) ||
    (a === 198 && (b === 18 || b === 19)) ||
    a >= 224
  )
}

function parseIPv6Words(rawHost: string): number[] | null {
  const host = rawHost.replace(/^\[|\]$/g, '').split('%')[0].toLowerCase()
  if (!host || !host.includes(':')) return null
  const halves = host.split('::')
  if (halves.length > 2) return null

  const parsePart = (part: string): number[] | null => {
    if (!part) return []
    const segs = part.split(':')
    const words: number[] = []
    for (let i = 0; i < segs.length; i++) {
      const seg = segs[i]
      if (seg.includes('.')) {
        if (i !== segs.length - 1) return null
        const v4 = parseIPv4Literal(seg)
        if (v4 === null || v4 < 0) return null
        words.push((v4 >>> 16) & 0xffff, v4 & 0xffff)
      } else {
        if (!/^[0-9a-f]{1,4}$/i.test(seg)) return null
        words.push(Number.parseInt(seg, 16))
      }
    }
    return words
  }

  const left = parsePart(halves[0])
  if (!left) return null
  if (halves.length === 1) return left.length === 8 ? left : null
  const right = parsePart(halves[1])
  if (!right) return null
  const missing = 8 - (left.length + right.length)
  if (missing < 1) return null
  return [...left, ...Array.from({ length: missing }, () => 0), ...right]
}

function isDisallowedIPv6(rawHost: string): boolean {
  const words = parseIPv6Words(rawHost)
  if (!words) return true
  if (words.slice(0, 7).every((w) => w === 0) && (words[7] === 0 || words[7] === 1)) return true
  if ((words[0] & 0xfe00) === 0xfc00) return true
  if ((words[0] & 0xffc0) === 0xfe80) return true
  if ((words[0] & 0xff00) === 0xff00) return true
  if (words.slice(0, 5).every((w) => w === 0) && (words[5] === 0xffff || words[5] === 0)) {
    return isDisallowedIPv4Int(((words[6] << 16) | words[7]) >>> 0)
  }
  return false
}

function checkOutboundHost(rawHost: string, reason: string): void {
  const host = rawHost.trim().toLowerCase().replace(/\.+$/, '')
  const reject = () => {
    throw new PreviewError(400, '上游地址被安全策略拦截', reason)
  }
  if (!host || host === 'localhost' || host.endsWith('.localhost') || host.endsWith('.local') || host.endsWith('.internal')) {
    reject()
  }
  if (host.includes(':') || host.startsWith('[')) {
    if (isDisallowedIPv6(host)) reject()
    return
  }
  const v4 = parseIPv4Literal(host)
  if (v4 !== null) {
    if (isDisallowedIPv4Int(v4)) reject()
    return
  }
  const labels = host.split('.')
  if (labels.length >= 1 && labels.every((l) => /^(?:0x[0-9a-f]+|0[0-7]*|\d+)$/i.test(l))) {
    reject()
  }
}

export function assertPublicOutboundTarget(
  rawUrl: string,
  reason = 'SUBSITE_ACCOUNT_SSRF_REJECTED',
): string {
  const trimmed = rawUrl.trim()
  if (!trimmed) return ''
  const reject = () => {
    throw new PreviewError(400, '上游地址被安全策略拦截', reason)
  }
  // eslint-disable-next-line no-control-regex
  if (/[\x00-\x1f\x7f\\]/.test(trimmed)) reject()
  let parsed: URL
  try {
    parsed = new URL(trimmed)
  } catch {
    throw new PreviewError(400, '上游地址被安全策略拦截', reason)
  }
  if ((parsed.protocol !== 'http:' && parsed.protocol !== 'https:') || parsed.username || parsed.password) {
    reject()
  }
  const authorityMatch = trimmed.match(/^[a-z][a-z0-9+.-]*:\/\/([^/?#]+)/i)
  if (!authorityMatch || authorityMatch[1].includes('@')) {
    throw new PreviewError(400, '上游地址被安全策略拦截', reason)
  }
  const authority = authorityMatch[1]
  const rawHost = authority.startsWith('[')
    ? authority.slice(0, authority.indexOf(']') + 1)
    : authority.replace(/:\d+$/, '')
  checkOutboundHost(rawHost, reason)
  checkOutboundHost(parsed.hostname, reason)
  return trimmed
}
