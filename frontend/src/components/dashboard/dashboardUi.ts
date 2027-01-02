import { computed } from 'vue'
import { useChartTheme, type ChartTheme } from '@/components/charts/chartTheme'

/**
 * Shared look for the admin and user dashboards, after the Nuxt UI dashboard template
 * (nuxt-ui-templates/dashboard-vue: HomeStats, HomeChart, HomeSales).
 */

export interface DashboardQuickLink {
  label: string
  to: string
  icon: string
  description?: string
  badge?: string | number
  badgeColor?: 'primary' | 'neutral' | 'success' | 'warning' | 'error' | 'info'
  primary?: boolean
}

/** Stat grid (UPageGrid): two columns on phones, joined four-column block from lg. */
export const statGridClass = 'grid-cols-2 gap-3 sm:gap-4 lg:grid-cols-4 lg:gap-px'

/** Stat tile (UPageCard variant="subtle"): matte-carbon surface, quiet borderless icon, sentence-case label. */
export const statCardUi = {
  root: 'bg-default transition-colors duration-150 hover:bg-muted/65 dark:shadow-[inset_0_1px_0_rgb(255_255_255/0.035)]',
  // Tiles in a row share one height. content-start (lg grid) and a non-growing wrapper
  // (flex column below lg) keep everything packed at the top, so the numbers line up
  // whether or not a tile has a sub line.
  container: 'gap-y-2 p-4 sm:p-5 content-start',
  wrapper: 'flex-none items-start',
  leading: 'mb-1 inline-flex items-center justify-center text-muted',
  leadingIcon: 'size-4 text-muted',
  title: 'text-xs font-medium text-muted',
}

/** Shared hairline card shell for chart panels (flat surface, no light drop shadow, overflow-visible for header popovers). */
export const chartCardUi = {
  root: 'min-w-0 overflow-visible bg-default ring-default shadow-none rounded-xl dark:shadow-[inset_0_1px_0_rgb(255_255_255/0.035)]',
  header: 'flex flex-wrap items-center justify-between gap-3 px-4 py-4 sm:px-5',
  body: 'p-4 sm:p-5',
}

/**
 * Corner classes for one tile of a joined stat grid (lg: four columns, 1px gaps, the
 * rings meet as hairlines). Only convex outer corners keep their radius, so a short last
 * row still reads as one block. Below lg the tiles stay separate rounded cards.
 */
export function statCorners(index: number, count: number, columns = 4): string {
  const column = index % columns
  const hasLeft = column > 0
  const hasRight = column < columns - 1 && index + 1 < count
  const hasAbove = index >= columns
  const hasBelow = index + columns < count
  return [
    'lg:rounded-none',
    !hasLeft && !hasAbove && 'lg:rounded-tl-lg',
    !hasRight && !hasAbove && 'lg:rounded-tr-lg',
    !hasLeft && !hasBelow && 'lg:rounded-bl-lg',
    !hasRight && !hasBelow && 'lg:rounded-br-lg',
  ].filter(Boolean).join(' ')
}

/** Dashboard tables (UTable), as HomeSales: tinted rounded header row, hairline rows. */
export const dashboardTableUi = {
  base: 'border-separate border-spacing-0',
  thead: '[&>tr]:bg-elevated/50 [&>tr]:after:content-none',
  tbody: '[&>tr]:last:[&>td]:border-b-0',
  th: 'first:rounded-l-lg last:rounded-r-lg border-y border-default first:border-l last:border-r',
  td: 'border-b border-default',
}

/** Same as dashboardTableUi with shorter rows, for lists that sit next to a chart. */
export const compactTableUi = {
  ...dashboardTableUi,
  th: `${dashboardTableUi.th} py-2.5`,
  td: `${dashboardTableUi.td} py-2.5`,
}

const MODERN_COLOR = /^(oklch|oklab|lab|lch|color)\(/i

function toHex(red: number, green: number, blue: number): string {
  const byte = (value: number) => Math.min(255, Math.max(0, Math.round(value))).toString(16).padStart(2, '0')
  return `#${byte(red)}${byte(green)}${byte(blue)}`
}

/** `color(srgb 0.87 0.56 0.67)` -> #rrggbb. Out-of-gamut components clamp, like a canvas fill does. */
function srgbFunctionToHex(value: string): string | null {
  const match = value.match(/^color\(\s*srgb\s+(-?[\d.]+)\s+(-?[\d.]+)\s+(-?[\d.]+)/i)
  if (!match) return null
  return toHex(Number(match[1]) * 255, Number(match[2]) * 255, Number(match[3]) * 255)
}

/**
 * Resolves oklch()/lab()/... to #rrggbb. The first way asks the style engine (`color-mix` in srgb makes
 * getComputedStyle answer in sRGB) — no canvas, so no GPU readback. The 1x1 canvas stays as the last resort
 * for engines that cannot mix: on a cold dashboard load its getImageData cost about 200 ms per color.
 */
function modernColorToHex(value: string): string | null {
  const probe = document.createElement('span')
  probe.style.cssText = `position:absolute;visibility:hidden;pointer-events:none;color:color-mix(in srgb, ${value} 100%, transparent)`
  document.body.appendChild(probe)
  const mixed = getComputedStyle(probe).color
  probe.remove()
  const fromStyle = srgbFunctionToHex(mixed) ?? mixed.match(/^rgba?\(\s*([\d.]+)[\s,]+([\d.]+)[\s,]+([\d.]+)/i)
  if (typeof fromStyle === 'string') return fromStyle
  if (fromStyle) return toHex(Number(fromStyle[1]), Number(fromStyle[2]), Number(fromStyle[3]))

  const context = document.createElement('canvas').getContext('2d')
  if (!context) return null
  context.fillStyle = value
  context.fillRect(0, 0, 1, 1)
  const [red, green, blue] = context.getImageData(0, 0, 1, 1).data
  return toHex(red, green, blue)
}

/** Reads a CSS color as #rrggbb; Chart.js series need hex to add alpha suffixes. */
export function cssColorToHex(color: string): string | null {
  const value = color.trim()
  if (/^#[0-9a-f]{6}$/i.test(value)) return value.toLowerCase()
  const rgb = value.match(/^rgba?\(\s*([\d.]+)[\s,]+([\d.]+)[\s,]+([\d.]+)/i)
  if (rgb) return toHex(Number(rgb[1]), Number(rgb[2]), Number(rgb[3]))
  const srgb = srgbFunctionToHex(value)
  if (srgb) return srgb
  if (!MODERN_COLOR.test(value)) return null
  return modernColorToHex(value)
}

type ScalarChartThemeKey = Exclude<keyof ChartTheme, 'categorical'>

const CHART_THEME_VAR_MAP: Readonly<Record<string, ScalarChartThemeKey>> = {
  '--ui-primary': 'primary',
  '--ui-bg': 'surface',
  '--ui-text-muted': 'text',
  '--ui-text-highlighted': 'tooltipTitle',
  '--ui-border': 'tooltipBorder',
  '--ui-border-muted': 'grid',
}

function readCssColor(variable: string): string | null {
  if (typeof document === 'undefined' || !document.documentElement) return null
  const probe = document.createElement('span')
  probe.style.cssText = `display:none;color:color-mix(in srgb, var(${variable}) 100%, transparent)`
  if (!probe.style.color) probe.style.color = `var(${variable})`
  document.documentElement.appendChild(probe)
  const color = getComputedStyle(probe).color
  probe.remove()
  return color ? cssColorToHex(color) : null
}

/**
 * A theme token (e.g. --ui-primary) as a hex color for Chart.js. Reuses the shared
 * chartTheme singleton so dashboard charts share one observer and zero duplicate probes.
 */
export function useThemeColor(variable: string, fallback: string) {
  const chartTheme = useChartTheme()
  return computed(() => {
    const mapped = CHART_THEME_VAR_MAP[variable]
    if (mapped) return chartTheme.value[mapped] || fallback
    void chartTheme.value
    return readCssColor(variable) ?? fallback
  })
}
