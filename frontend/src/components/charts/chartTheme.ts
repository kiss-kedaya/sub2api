import { computed, onBeforeUnmount, onMounted, ref, type ComputedRef } from 'vue'
import { Chart as ChartJS, type Plugin } from 'chart.js'
import { isThemeSwitching } from '@/theme/switching'

/**
 * Chart colours & shared primitives.
 * - Chrome tokens (`primary`, `text`, `grid`, `surface`, `tooltip*`) resolve live from Nuxt UI
 *   `--ui-*` CSS variables via zero-GPU-readback sRGB probes so dark mode and Appearance changes
 *   propagate automatically.
 * - Categorical & semantic data-viz series use a curated, Stripe/Vercel/Linear-grade Light + Dark
 *   calibrated hex palette with balanced chroma and high perceptual separation (zero muddy mixes).
 */

type Token = { css: string | null; light: string; dark: string }

const token = (css: string, light: string, dark = light): Token => ({ css, light, dark })
const palette = (light: string, dark: string): Token => ({ css: null, light, dark })

const SITE_THEME_STYLE_ID = 'site-theme-vars'

// Curated 15-color categorical palette (Light 500-grade on soft studio off-white; Dark 400-grade on matte obsidian).
// Ordered to alternate cool/fresh/warm hues so adjacent donut slices and multi-line series stay crisp and distinct.
const CATEGORICAL: Token[] = [
  palette('#3b82f6', '#60a5fa'), // 0  Studio Blue
  palette('#10b981', '#34d399'), // 1  Emerald
  palette('#6366f1', '#818cf8'), // 2  Indigo
  palette('#f59e0b', '#fbbf24'), // 3  Warm Amber
  palette('#06b6d4', '#22d3ee'), // 4  Sky Cyan
  palette('#f43f5e', '#fb7185'), // 5  Soft Rose
  palette('#8b5cf6', '#a78bfa'), // 6  Vivid Violet
  palette('#f97316', '#fb923c'), // 7  Warm Tangerine
  palette('#14b8a6', '#2dd4bf'), // 8  Lagoon Teal
  palette('#ec4899', '#f472b6'), // 9  Berry Pink
  palette('#0ea5e9', '#38bdf8'), // 10 Azure Sky
  palette('#22c55e', '#4ade80'), // 11 Fresh Mint
  palette('#a855f7', '#c084fc'), // 12 Orchid Purple
  palette('#eab308', '#facc15'), // 13 Sunlit Gold
  palette('#64748b', '#94a3b8')  // 14 Cool Slate
]

const TOKENS = {
  /** Axis ticks, legend labels and the default single-series line. */
  text: token('var(--ui-text-muted)', '#636d80', '#9e9ea4'),
  grid: token('var(--ui-border-muted)', '#eceff5', '#1c1c1e'),
  surface: token('var(--ui-bg)', '#fbfcfd', '#121213'),
  tooltipBg: token('var(--ui-bg)', '#fbfcfd', '#121213'),
  tooltipTitle: token('var(--ui-text-highlighted)', '#262b35', '#e6e6e9'),
  tooltipBody: token('var(--ui-text-muted)', '#636d80', '#9e9ea4'),
  tooltipBorder: token('var(--ui-border)', '#e3e6ee', '#242427'),
  /** The "others" slice of a ranking / aggregated long-tail slice and secondary dashed series. */
  other: palette('#94a3b8', '#71717a'),
  primary: token('var(--ui-primary)', '#2f63cf', '#61a3f5'),
  input: palette('#3b82f6', '#60a5fa'),
  output: palette('#10b981', '#34d399'),
  cacheCreation: palette('#f59e0b', '#fbbf24'),
  cacheRead: palette('#06b6d4', '#22d3ee'),
  cacheHitRate: palette('#7c3aed', '#a78bfa'),
  danger: palette('#f43f5e', '#fb7185')
} as const

export type ChartTheme = { [K in keyof typeof TOKENS]: string } & { categorical: string[] }

const isRenderingEngine = () =>
  typeof window !== 'undefined' && typeof document !== 'undefined' && !/jsdom/i.test(navigator.userAgent)

const toHex = (r: number, g: number, b: number, a = 1) => {
  const part = (value: number) => Math.round(Math.min(255, Math.max(0, value))).toString(16).padStart(2, '0')
  return `#${part(r)}${part(g)}${part(b)}${a >= 0.999 ? '' : part(a * 255)}`
}

const UNIQUE_CSS = Array.from(
  new Set<string>(
    [...Object.values(TOKENS), ...CATEGORICAL]
      .map((t) => t.css)
      .filter((css): css is string => css !== null)
  )
)

let probeHost: HTMLSpanElement | null = null
let probeNodes: Map<string, HTMLSpanElement> | null = null
let fallbackCtx: CanvasRenderingContext2D | null | undefined

function ensureProbes(): Map<string, HTMLSpanElement> {
  if (probeHost && probeNodes && probeHost.isConnected) return probeNodes
  const host = document.createElement('span')
  host.setAttribute('data-chart-theme-probe', '')
  host.setAttribute('aria-hidden', 'true')
  host.style.display = 'none'
  const nodes = new Map<string, HTMLSpanElement>()
  for (const css of UNIQUE_CSS) {
    const span = document.createElement('span')
    // Ask the style engine to convert oklab()/oklch() chains straight to sRGB via color-mix,
    // completely avoiding canvas.getImageData() GPU readbacks.
    span.style.color = `color-mix(in srgb, ${css} 100%, transparent)`
    if (!span.style.color) span.style.color = css
    host.appendChild(span)
    nodes.set(css, span)
  }
  document.documentElement.appendChild(host)
  probeHost = host
  probeNodes = nodes
  return nodes
}

function disposeProbes(): void {
  probeHost?.remove()
  probeHost = null
  probeNodes = null
}

function getFallbackCanvasContext(): CanvasRenderingContext2D | null {
  if (fallbackCtx !== undefined) return fallbackCtx
  const canvas = document.createElement('canvas')
  canvas.width = canvas.height = 1
  fallbackCtx = canvas.getContext('2d', { willReadFrequently: true })
  return fallbackCtx
}

function normalizeColor(color: string, fallback: string): string {
  const rgb = /^rgba?\(\s*([\d.]+)[,\s]+([\d.]+)[,\s]+([\d.]+)(?:\s*[,/]\s*([\d.]+)(%?))?\s*\)$/i.exec(color)
  if (rgb) {
    const alpha = rgb[4] === undefined ? 1 : Number(rgb[4]) / (rgb[5] ? 100 : 1)
    return toHex(Number(rgb[1]), Number(rgb[2]), Number(rgb[3]), alpha)
  }
  const srgb = /^color\(\s*srgb\s+(-?[\d.]+)\s+(-?[\d.]+)\s+(-?[\d.]+)(?:\s*\/\s*([\d.]+)(%?))?\s*\)$/i.exec(color)
  if (srgb) {
    const alpha = srgb[4] === undefined ? 1 : Number(srgb[4]) / (srgb[5] ? 100 : 1)
    return toHex(Number(srgb[1]) * 255, Number(srgb[2]) * 255, Number(srgb[3]) * 255, alpha)
  }
  const ctx = getFallbackCanvasContext()
  if (!ctx) return fallback
  ctx.clearRect(0, 0, 1, 1)
  ctx.fillStyle = fallback
  ctx.fillStyle = color
  ctx.fillRect(0, 0, 1, 1)
  const [r, g, b, a] = ctx.getImageData(0, 0, 1, 1).data
  return toHex(r, g, b, a / 255)
}

function readSiteThemeCss(): string {
  if (typeof document === 'undefined') return ''
  return document.getElementById(SITE_THEME_STYLE_ID)?.textContent ?? ''
}

// One observer & one shared computed theme for all mounted charts: dark-mode toggles and
// Appearance changes bump the version only when `.dark` or `#site-theme-vars` actually changes.
const RESOLVED_THEME_CACHE_MAX = 8
const resolvedThemeCache = new Map<string, ChartTheme>()

const themeVersion = ref(0)
let users = 0
let observer: MutationObserver | null = null
let lastDark: boolean | null = null
let lastThemeCss: string | null = null

/** Clear cached resolved themes (used by specs to test cold resolution deterministically). */
export function clearChartThemeCache(): void {
  resolvedThemeCache.clear()
  lastDark = null
  lastThemeCss = null
  themeVersion.value++
}

function resolveTheme(): ChartTheme {
  const dark = typeof document !== 'undefined' && document.documentElement.classList.contains('dark')
  const siteThemeCss = readSiteThemeCss()
  lastDark = dark
  lastThemeCss = siteThemeCss

  if (!isRenderingEngine()) {
    const read = (t: Token) => (dark ? t.dark : t.light)
    const entries = Object.entries(TOKENS).map(([key, t]) => [key, read(t)])
    return { ...(Object.fromEntries(entries) as { [K in keyof typeof TOKENS]: string }), categorical: CATEGORICAL.map(read) }
  }

  const cacheKey = `${dark ? '1' : '0'}:${siteThemeCss}`
  const cached = resolvedThemeCache.get(cacheKey)
  if (cached) {
    // Refresh insertion order for bounded LRU eviction.
    resolvedThemeCache.delete(cacheKey)
    resolvedThemeCache.set(cacheKey, cached)
    return cached
  }

  const probes = ensureProbes()
  // Pure read batch with zero interleaved style writes: Blink performs at most one style recalc.
  const computedByCss = new Map<string, string>()
  for (const [css, span] of probes) {
    computedByCss.set(css, getComputedStyle(span).color)
  }

  const read = (t: Token) => {
    const fallback = dark ? t.dark : t.light
    if (t.css === null) return fallback
    const computedColor = computedByCss.get(t.css)
    return computedColor ? normalizeColor(computedColor, fallback) : fallback
  }

  const entries = Object.entries(TOKENS).map(([key, t]) => [key, read(t)])
  const resolved: ChartTheme = {
    ...(Object.fromEntries(entries) as { [K in keyof typeof TOKENS]: string }),
    categorical: CATEGORICAL.map(read)
  }
  if (resolvedThemeCache.size >= RESOLVED_THEME_CACHE_MAX) {
    const oldest = resolvedThemeCache.keys().next().value
    if (oldest !== undefined) resolvedThemeCache.delete(oldest)
  }
  resolvedThemeCache.set(cacheKey, resolved)
  return resolved
}

const sharedChartTheme: ComputedRef<ChartTheme> = computed(() => {
  void themeVersion.value
  return resolveTheme()
})

function syncThemeVersion(): void {
  if (typeof document === 'undefined') return
  const dark = document.documentElement.classList.contains('dark')
  const css = readSiteThemeCss()
  if (dark !== lastDark || css !== lastThemeCss) {
    lastDark = dark
    lastThemeCss = css
    themeVersion.value++
  }
}

const isThemeNode = (node: Node | null) =>
  node instanceof Element
    ? node.id === SITE_THEME_STYLE_ID
    : !!node?.parentElement && node.parentElement.id === SITE_THEME_STYLE_ID

function startObserving() {
  if (typeof MutationObserver === 'undefined' || typeof document === 'undefined') return
  if (lastDark === null) {
    lastDark = document.documentElement.classList.contains('dark')
    lastThemeCss = readSiteThemeCss()
  }
  observer = new MutationObserver((records) => {
    const relevant = records.some((record) =>
      record.type === 'attributes' ||
      isThemeNode(record.target) ||
      [...record.addedNodes, ...record.removedNodes].some(isThemeNode)
    )
    if (relevant) syncThemeVersion()
  })
  observer.observe(document.documentElement, { attributes: true, attributeFilter: ['class'] })
  observer.observe(document.head, { childList: true, subtree: true, characterData: true })
}

const savedAnimation = new WeakMap<object, { had: boolean; value: unknown }>()

/**
 * While the page cross-fades between day and night (useSiteTheme.ts) a chart should simply repaint in its new
 * colours. Left alone, Chart.js replays its whole animation from the old colours, one main-thread frame at a
 * time, underneath a fade that already runs on the compositor. Only updates inside that window are affected;
 * the chart's own animation setting is put back as soon as the update is done.
 */
export const themeSwitchNoReplay: Plugin = {
  id: 'themeSwitchNoReplay',
  beforeUpdate(chart) {
    if (!isThemeSwitching()) return
    const own = chart.config.options as unknown as Record<string, unknown>
    savedAnimation.set(chart, { had: Object.prototype.hasOwnProperty.call(own, 'animation'), value: own.animation })
    chart.options.animation = false
  },
  afterUpdate(chart) {
    const saved = savedAnimation.get(chart)
    if (!saved) return
    savedAnimation.delete(chart)
    chart.options.animation = (saved.had ? saved.value : undefined) as never
  }
}
// Global on purpose: every chart that is on screen when the visitor flips the mode gets it, wherever it was built.
ChartJS.register(themeSwitchNoReplay)

/** Reactive chart colours for the calling component (shared module-level singleton). */
export function useChartTheme(): ComputedRef<ChartTheme> {
  if (users === 0 && lastDark !== null) syncThemeVersion()
  onMounted(() => {
    if (users++ === 0) {
      if (lastDark !== null) syncThemeVersion()
      startObserving()
    }
  })
  onBeforeUnmount(() => {
    if (--users === 0) {
      observer?.disconnect()
      observer = null
      disposeProbes()
    }
  })
  return sharedChartTheme
}

/** Quiet segmented toggle for chart headers: neutral track, raised segment for the active item. */
export const segmentedTabsUi = {
  root: 'gap-0',
  list: 'w-auto bg-elevated p-0.5',
  indicator: 'bg-default shadow-xs ring ring-default',
  trigger: 'px-2.5 py-1 text-xs font-medium data-[state=active]:text-highlighted'
}

/** Minimal underline toggle for table-first distribution headers. */
export const underlineTabsUi = {
  root: 'gap-0',
  list: 'w-auto gap-4 bg-transparent p-0 mb-0 border-b border-default',
  indicator: 'top-auto -bottom-px h-0.5 bg-(--ui-text-highlighted) rounded-full',
  trigger: 'px-0.5 py-1.5 text-xs font-medium text-muted data-[state=active]:text-highlighted data-[state=active]:font-semibold'
}

/** Doughnut slices separated by a clean surface hairline with subtle rounded ends. */
export function doughnutDataset(theme: ChartTheme, data: number[], backgroundColor: string[]) {
  return {
    data,
    backgroundColor,
    borderColor: theme.surface,
    borderWidth: 2,
    hoverBorderWidth: 2,
    borderRadius: 4,
    hoverOffset: 5
  }
}

export interface AggregatedDoughnutResult {
  labels: string[]
  data: number[]
  backgroundColor: string[]
  /** Number of leading items from the sorted input that kept their own categorical slice. */
  directCount: number
  /** Color for each row index in the original sorted list (folded tail rows map to `theme.other`). */
  rowColorForIndex: (index: number) => string
}

/**
 * Aggregate long-tail slices into a single neutral "Other" slice so doughnut rings never dissolve
 * into jagged 1px slivers, while keeping the accompanying table's full breakdown intact.
 *
 * Rules:
 * - Only positive values enter the ring (zero-value slices leave stray border hairlines in Chart.js).
 * - Up to `maxSlices` (default 7) primary slices keep distinct categorical hues.
 * - When more than `maxSlices + 1` positive slices exist (or multiple trailing slices are each < 1.2%),
 *   the tail merges cleanly into one neutral `otherLabel` slice painted in `theme.other`.
 */
export function aggregateDoughnutSlices<T>(
  items: readonly T[],
  getLabel: (item: T) => string,
  getValue: (item: T) => number,
  theme: ChartTheme,
  otherLabel: string,
  maxSlices = 7
): AggregatedDoughnutResult {
  const positive = items
    .map((item, sourceIndex) => {
      const raw = getValue(item)
      const value = Number.isFinite(raw) ? raw : 0
      return { item, sourceIndex, label: getLabel(item), value }
    })
    .filter((entry) => entry.value > 0)

  const total = positive.reduce((sum, entry) => sum + entry.value, 0)
  if (positive.length === 0 || total <= 0) {
    return {
      labels: [],
      data: [],
      backgroundColor: [],
      directCount: 0,
      rowColorForIndex: () => theme.other
    }
  }

  let cutIndex = positive.length
  if (positive.length > maxSlices + 1) {
    cutIndex = maxSlices
  }
  // Fold consecutive microscopic tail slices (< 1.2% share) when at least 2 tail items exist.
  const minSliceShare = 0.012
  while (cutIndex > 1 && positive.length - (cutIndex - 1) >= 2 && positive[cutIndex - 1].value / total < minSliceShare) {
    cutIndex -= 1
  }

  const head = positive.slice(0, cutIndex)
  const tail = positive.slice(cutIndex)
  const labels = head.map((entry) => entry.label)
  const data = head.map((entry) => entry.value)
  const backgroundColor = head.map((_, idx) => theme.categorical[idx % theme.categorical.length])

  const colorBySourceIndex = new Map<number, string>()
  head.forEach((entry, idx) => {
    colorBySourceIndex.set(entry.sourceIndex, backgroundColor[idx])
  })

  if (tail.length > 0) {
    const tailSum = tail.reduce((sum, entry) => sum + entry.value, 0)
    labels.push(otherLabel)
    data.push(tailSum)
    backgroundColor.push(theme.other)
  }

  return {
    labels,
    data,
    backgroundColor,
    directCount: head.length,
    rowColorForIndex: (index: number) => colorBySourceIndex.get(index) ?? theme.other
  }
}

/**
 * Format an ISO / SQL timestamp string into a compact, horizontal-friendly axis label:
 * - Hourly timestamps (`YYYY-MM-DD HH:MM` or `YYYY-MM-DDTHH:MM`):
 *   shows `MM-DD HH:MM` on the first shown tick or day change, and crisp `HH:MM` within the same day.
 * - Daily timestamps (`YYYY-MM-DD`): shows `MM-DD`.
 */
export function formatTrendAxisLabel(raw: string, previousShownRaw?: string): string {
  const trimmed = (raw || '').trim()
  if (!trimmed) return ''

  const match = /^(\d{4})-(\d{2}-\d{2})(?:[T ](\d{2}:\d{2}))?/.exec(trimmed)
  if (!match) return trimmed
  const [, , monthDay, hourMin] = match
  if (!hourMin) return monthDay

  if (previousShownRaw) {
    const prevMatch = /^(\d{4})-(\d{2}-\d{2})(?:[T ](\d{2}:\d{2}))?/.exec(previousShownRaw.trim())
    if (prevMatch && prevMatch[2] === monthDay) {
      return hourMin
    }
  }
  return `${monthDay} ${hourMin}`
}

/**
 * Chart.js X-axis `ticks.callback` factory that renders compact horizontal timestamps using the
 * previously emitted visible tick for day-boundary detection (works cleanly with `autoSkip: true`).
 *
 * Chart.js formats labels before `autoSkip` runs, so the callback only sees the previous data
 * point, not the previous visible tick. Pass `preserveDates` to keep `MM-DD` on every tick when
 * a skipped midnight would otherwise drop day context.
 */
export function createCompactTimeTickCallback(
  labels: readonly string[],
  options: { preserveDates?: boolean } = {}
) {
  return function (this: { getLabelForValue?: (value: number) => string }, value: string | number, index: number, ticks: Array<{ value: number }>) {
    const idx = typeof value === 'number' ? value : Number(value)
    const raw = Number.isInteger(idx) && idx >= 0 && idx < labels.length
      ? labels[idx]
      : (this?.getLabelForValue ? this.getLabelForValue(idx) : String(value))

    if (options.preserveDates) return formatTrendAxisLabel(raw)

    let prevRaw: string | undefined
    if (index > 0 && Array.isArray(ticks) && ticks[index - 1] !== undefined) {
      const prevIdx = ticks[index - 1].value
      if (Number.isInteger(prevIdx) && prevIdx >= 0 && prevIdx < labels.length) {
        prevRaw = labels[prevIdx]
      }
    }
    return formatTrendAxisLabel(raw, prevRaw)
  }
}

/** Vertical area-fill gradient cached per chartArea so dark/light switches never reuse stale fills. */
export function makeAreaGradient(color: string, peakAlpha = 0.18, midAlpha = 0.06) {
  const gradientCache = new WeakMap<object, CanvasGradient>()
  const toAlphaHex = (a: number) => Math.round(Math.min(1, Math.max(0, a)) * 255).toString(16).padStart(2, '0')
  const peak = toAlphaHex(peakAlpha)
  const mid = toAlphaHex(midAlpha)
  return (context: { chart: { chartArea?: { top: number; bottom: number; left: number; right: number }; canvas: HTMLCanvasElement } }) => {
    const { chartArea, canvas } = context.chart
    if (!chartArea || !canvas) return `${color}0c`
    const key = chartArea as unknown as object
    let gradient = gradientCache.get(key)
    if (!gradient) {
      const ctx = canvas.getContext('2d')
      if (!ctx) return `${color}0c`
      gradient = ctx.createLinearGradient(0, chartArea.top, 0, chartArea.bottom)
      gradient.addColorStop(0, `${color}${peak}`)
      gradient.addColorStop(0.7, `${color}${mid}`)
      gradient.addColorStop(1, `${color}00`)
      gradientCache.set(key, gradient)
    }
    return gradient
  }
}

/** Crisp solid-dot legend label generator so filled-area line datasets never draw hollow legend rings. */
export function solidPointLegendLabels(theme: ChartTheme) {
  return {
    color: theme.text,
    usePointStyle: true,
    pointStyle: 'circle' as const,
    boxWidth: 6,
    boxHeight: 6,
    padding: 12,
    font: { size: 11 },
    generateLabels: (chart: any) => {
      const base = ChartJS.defaults.plugins.legend.labels.generateLabels(chart)
      return base.map((item: any) => {
        const ds = chart.data?.datasets?.[item.datasetIndex ?? -1]
        const dotColor = typeof ds?.borderColor === 'string' ? ds.borderColor : item.strokeStyle
        return {
          ...item,
          fillStyle: dotColor,
          strokeStyle: dotColor,
          lineWidth: 0
        }
      })
    }
  }
}

/** Tooltip chrome like Nuxt UI popovers: page background, hairline border, crisp circular swatches. */
export function chartTooltipStyle(theme: ChartTheme) {
  return {
    backgroundColor: theme.tooltipBg,
    titleColor: theme.tooltipTitle,
    bodyColor: theme.tooltipBody,
    footerColor: theme.tooltipBody,
    borderColor: theme.tooltipBorder,
    borderWidth: 1,
    padding: 12,
    cornerRadius: 8,
    boxWidth: 8,
    boxHeight: 8,
    boxPadding: 5,
    titleMarginBottom: 6,
    bodySpacing: 4,
    footerMarginTop: 6,
    usePointStyle: true,
    pointStyle: 'circle' as const,
    titleFont: { size: 12, weight: 600 as const },
    bodyFont: { size: 12 },
    footerFont: { size: 11 }
  }
}

export function toFiniteChartNumber(value: unknown): number {
  const n = Number(value)
  return Number.isFinite(n) ? n : 0
}

export function formatChartTokens(value: unknown): string {
  const safe = toFiniteChartNumber(value)
  if (safe >= 1_000_000_000) return `${(safe / 1_000_000_000).toFixed(2)}B`
  if (safe >= 1_000_000) return `${(safe / 1_000_000).toFixed(2)}M`
  if (safe >= 1_000) return `${(safe / 1_000).toFixed(2)}K`
  return safe.toLocaleString()
}

export function formatChartCost(value: unknown): string {
  const safe = toFiniteChartNumber(value)
  if (safe >= 1000) return `${(safe / 1000).toFixed(2)}K`
  if (safe >= 1) return safe.toFixed(2)
  if (safe >= 0.01) return safe.toFixed(3)
  return safe.toFixed(4)
}

/** Mix a #rrggbb hex toward white (amount > 0) or black (amount < 0) for theme-aware hover states. */
export function shiftHexLuminance(hex: string, amount: number): string {
  const clean = hex.trim().replace(/^#/, '')
  if (!/^[0-9a-f]{6}$/i.test(clean)) return hex
  const target = amount >= 0 ? 255 : 0
  const weight = Math.min(1, Math.max(0, Math.abs(amount)))
  const r = parseInt(clean.slice(0, 2), 16)
  const g = parseInt(clean.slice(2, 4), 16)
  const b = parseInt(clean.slice(4, 6), 16)
  return toHex(r + (target - r) * weight, g + (target - g) * weight, b + (target - b) * weight)
}

/** True when a #rrggbb surface hex is dark (luminance < 0.5), avoiding direct DOM `.dark` reads. */
export function isDarkHexSurface(hex: string): boolean {
  const clean = hex.trim().replace(/^#/, '')
  if (!/^[0-9a-f]{6}$/i.test(clean)) return false
  const r = parseInt(clean.slice(0, 2), 16)
  const g = parseInt(clean.slice(2, 4), 16)
  const b = parseInt(clean.slice(4, 6), 16)
  return (0.299 * r + 0.587 * g + 0.114 * b) < 128
}
