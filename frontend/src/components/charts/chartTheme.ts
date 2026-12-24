import { computed, onBeforeUnmount, onMounted, ref, type ComputedRef } from 'vue'
import { Chart as ChartJS, type Plugin } from 'chart.js'
import { isThemeSwitching } from '@/theme/switching'

/**
 * Chart colours taken from the Nuxt UI tokens (`--ui-*`) and resolved to hex, so chart.js can
 * paint them and `${hex}20`-style alpha suffixes keep working. They follow dark mode (the `dark`
 * class on <html>) and the admin's Appearance settings (the `#site-theme-vars` style element).
 * Without a rendering engine (jsdom in specs) every token falls back to the previous fixed colour.
 */

type Token = { css: string; light: string; dark: string }

const token = (css: string, light: string, dark = light): Token => ({ css, light, dark })
/** `weight`% of `color`, the rest `other` — tints / shades that stay inside the theme. */
const mix = (color: string, other: string, weight: number) =>
  `color-mix(in oklab, var(${color}) ${weight}%, var(${other}))`

const SITE_THEME_STYLE_ID = 'site-theme-vars'

// Slots 0-11 fall back to the palette the charts used before, so stored expectations stay valid.
const CATEGORICAL: Token[] = [
  token('var(--ui-info)', '#2f63cf', '#6eb4e2'),
  token('var(--ui-success)', '#247650', '#65c19a'),
  token('var(--ui-warning)', '#995a19', '#ddb565'),
  token('var(--ui-error)', '#bc3b3b', '#df8b8b'),
  token('var(--ui-primary)', '#2f63cf', '#61a3f5'),
  token(mix('--ui-info', '--ui-bg', 55), '#4e89cf'),
  token(mix('--ui-success', '--ui-bg', 55), '#499d7a'),
  token(mix('--ui-warning', '--ui-bg', 55), '#c78c44'),
  token(mix('--ui-error', '--ui-bg', 55), '#7d82cf'),
  token(mix('--ui-primary', '--ui-bg', 55), '#7ea448'),
  token(mix('--ui-info', '--ui-text-highlighted', 62), '#3797ad'),
  token(mix('--ui-success', '--ui-text-highlighted', 62), '#916ac7'),
  token(mix('--ui-warning', '--ui-text-highlighted', 62), '#4e89cf'),
  token(mix('--ui-error', '--ui-text-highlighted', 62), '#4a9e67'),
  token(mix('--ui-primary', '--ui-text-highlighted', 62), '#bfa13b')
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
  /** The "others" slice of a ranking. */
  other: token('var(--ui-text-dimmed)', '#737d8f', '#8e8e93'),
  primary: token('var(--ui-primary)', '#2f63cf', '#61a3f5'),
  input: token('var(--ui-info)', '#2f63cf', '#6eb4e2'),
  output: token('var(--ui-success)', '#247650', '#65c19a'),
  cacheCreation: token('var(--ui-warning)', '#995a19', '#ddb565'),
  cacheRead: token(mix('--ui-info', '--ui-bg', 55), '#4e89cf', '#6eb4e2'),
  cacheHitRate: token('var(--ui-primary)', '#2f63cf', '#61a3f5')
} as const

export type ChartTheme = { [K in keyof typeof TOKENS]: string } & { categorical: string[] }

const isRenderingEngine = () =>
  typeof window !== 'undefined' && typeof document !== 'undefined' && !/jsdom/i.test(navigator.userAgent)

const toHex = (r: number, g: number, b: number, a = 1) => {
  const part = (value: number) => Math.round(Math.min(255, Math.max(0, value))).toString(16).padStart(2, '0')
  return `#${part(r)}${part(g)}${part(b)}${a >= 0.999 ? '' : part(a * 255)}`
}

const UNIQUE_CSS = Array.from(
  new Set<string>([
    ...Object.values(TOKENS).map((t) => t.css),
    ...CATEGORICAL.map((t) => t.css)
  ])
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

/** Doughnut slices separated by a hairline in the page colour. */
export function doughnutDataset(theme: ChartTheme, data: number[], backgroundColor: string[]) {
  return { data, backgroundColor, borderColor: theme.surface, borderWidth: 2, hoverOffset: 4 }
}

/** Tooltip chrome like Nuxt UI popovers: page background, hairline border, muted body text. */
export function chartTooltipStyle(theme: ChartTheme) {
  return {
    backgroundColor: theme.tooltipBg,
    titleColor: theme.tooltipTitle,
    bodyColor: theme.tooltipBody,
    footerColor: theme.tooltipBody,
    borderColor: theme.tooltipBorder,
    borderWidth: 1,
    padding: 10,
    cornerRadius: 6,
    boxPadding: 4,
    usePointStyle: true
  }
}
