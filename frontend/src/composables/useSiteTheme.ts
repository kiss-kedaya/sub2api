import { computed, nextTick, readonly, ref } from 'vue'
import { THEME_SWITCHING_ATTR } from '@/theme/switching'
import {
  PALETTE_SHADES,
  paletteColor,
  paletteHex,
  paletteRgbChannels,
  type ChromaticPaletteName,
  type PaletteName,
  type PaletteShade
} from '@/theme/palettes'
import { DEFAULT_SITE_THEME, THEME_MODE_OPTIONS, normalizeSiteTheme, pick, type SiteThemeSettings, type ThemeFont, type ThemeMode } from '@/theme/settings'
import { getAppRuntimeContext } from '@runtime/context'
export * from '@/theme/settings'

// Same fallbacks as tailwind.config.js, ending in PingFang SC / Microsoft YaHei / sans-serif.
const SYSTEM_FONT_STACK = "system-ui, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, 'Helvetica Neue', Arial, 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', sans-serif"

/**
 * Font-family stacks only; this module writes no @font-face and fetches nothing
 * (Google Fonts is blocked for mainland China visitors). Public Sans and Inter
 * are self-hosted, latin only, by src/styles/fonts.css; Chinese text falls
 * through to PingFang SC / Microsoft YaHei. Noto Sans SC is too large to bundle,
 * so it is used only where it is installed. `system` writes nothing, so the
 * stylesheet's own font stack stays in charge.
 */
export const THEME_FONT_STACKS: Readonly<Record<ThemeFont, string | null>> = {
  system: null,
  'public-sans': `'Public Sans', ${SYSTEM_FONT_STACK}`,
  inter: `'Inter', ${SYSTEM_FONT_STACK}`,
  'noto-sans-sc': `'Noto Sans SC', ${SYSTEM_FONT_STACK}`
}

export const SITE_THEME_STYLE_ID = 'site-theme-vars'

// The console's --signal-* tokens live on these elements (styles/console-studio.css),
// so they are overridden there rather than on :root. AppLayout maintains `body.has-console-signal`
// so portalled overlays match in O(1) without a root `body:has(.console-signal)` invalidation bit.
const CONSOLE_SCOPE = ':is(.console-signal, body.has-console-signal > .modal-overlay, body.has-console-signal > .dialog-overlay, body.has-console-signal > .select-dropdown-portal, body.has-console-signal > .account-popover)'
// html:root.* outranks every :root / .dark / html:not(.dark) rule in the stylesheets
// regardless of load order (Vite may inject route CSS after this element).
const LIGHT = 'html:root:not(.dark)'
const DARK = 'html:root.dark'

type Vars = Record<string, string>

function rule(selector: string, vars: Vars): string {
  return `${selector}{${Object.entries(vars).map(([name, value]) => `${name}:${value};`).join('')}}`
}

function scale(prefix: string, palette: PaletteName, value: (palette: PaletteName, shade: PaletteShade) => string): Vars {
  return Object.fromEntries(PALETTE_SHADES.map((shade) => [`${prefix}-${shade}`, value(palette, shade)]))
}

/**
 * Builds the theme stylesheet from allowlisted settings. Default font stays an
 * optional override, while `--ui-radius` is always emitted so CSS never drifts
 * from `DEFAULT_SITE_THEME.theme_radius`. The shipped primary is Studio Blue
 * (gently chroma-tempered via oklab color-mix so accents stay calm and ergonomic).
 * Selecting `black` keeps a refined monochrome charcoal/silver accent in light
 * and dark modes without stark pitch-black or blinding-white glare.
 */
export function buildSiteThemeCss(input: unknown): string {
  const theme = normalizeSiteTheme(input)
  const neutral = theme.theme_neutral
  const chromatic: ChromaticPaletteName | null = theme.theme_primary === 'black' ? null : theme.theme_primary
  const primary: PaletteName = chromatic ?? neutral
  const neutralScale = scale('--ui-color-neutral', neutral, paletteColor)
  const lightPrimary = chromatic
    ? 'color-mix(in oklab, var(--ui-color-primary-600) 84%, var(--ui-color-neutral-600))'
    : paletteColor(neutral, 800)
  const darkPrimary = chromatic
    ? 'color-mix(in oklab, var(--ui-color-primary-400) 84%, var(--ui-color-neutral-400))'
    : '#e6e6e9'
  const light: Vars = {
    ...scale('--ui-color-primary', primary, paletteColor),
    ...neutralScale,
    '--ui-primary': lightPrimary
  }
  const dark: Vars = {
    ...scale('--ui-color-primary', primary, paletteColor),
    ...neutralScale,
    '--ui-primary': darkPrimary
  }
  // Keep the shipped default `neutral` at pure matte carbon black (#090909 / #121213 /
  // #2a2a2e / #1e1e21 from nuxt-ui-theme.css). When an admin opts into a tinted neutral
  // palette (slate/gray/zinc/stone), gently blend it into the dark surfaces & borders in
  // OKLab so both --ui-* and console --signal-* follow while preserving >= 4.5:1 AA ink.
  if (neutral !== DEFAULT_SITE_THEME.theme_neutral) {
    Object.assign(dark, {
      '--app-page-bg': 'color-mix(in oklab, var(--ui-color-neutral-950) 32%, #090909)',
      '--app-sidebar-bg': 'color-mix(in oklab, var(--ui-color-neutral-950) 36%, #0c0c0c)',
      '--ui-bg': 'color-mix(in oklab, var(--ui-color-neutral-950) 38%, #121213)',
      '--ui-bg-muted': 'color-mix(in oklab, var(--ui-color-neutral-900) 32%, #171719)',
      '--ui-bg-elevated': 'color-mix(in oklab, var(--ui-color-neutral-900) 36%, #1e1e21)',
      '--ui-bg-accented': 'color-mix(in oklab, var(--ui-color-neutral-800) 36%, #27272b)',
      '--ui-border': 'color-mix(in oklab, var(--ui-color-neutral-700) 32%, #2a2a2e)',
      '--ui-border-muted': 'color-mix(in oklab, var(--ui-color-neutral-800) 28%, #1c1c1e)',
      '--ui-border-accented': 'color-mix(in oklab, var(--ui-color-neutral-700) 36%, #343438)'
    })
  }
  light['--ui-radius'] = dark['--ui-radius'] = `${theme.theme_radius}rem`
  const fontStack = THEME_FONT_STACKS[theme.theme_font]
  if (fontStack) light['--font-sans'] = dark['--font-sans'] = fontStack

  const rules: string[] = []
  if (chromatic) {
    const lightHex = (shade: PaletteShade) => paletteHex(chromatic, shade)
    const lightRgb = (shade: PaletteShade, alpha: number) => `rgb(${paletteRgbChannels(chromatic, shade)} / ${alpha})`
    const darkHex = (shade: PaletteShade) => paletteHex(chromatic, shade)
    const darkRgb = (shade: PaletteShade, alpha: number) => `rgb(${paletteRgbChannels(chromatic, shade)} / ${alpha})`
    Object.assign(dark, scale('--c-primary', chromatic, paletteRgbChannels))
    Object.assign(light, scale('--c-primary', chromatic, paletteRgbChannels), {
      '--ui-sakura': lightHex(500),
      '--ui-halo': `0 0 0 3px ${lightRgb(500, 0.2)}`,
      '--ui-btn': `linear-gradient(180deg, ${lightHex(600)} 0%, ${lightHex(700)} 100%)`,
      '--ui-btn-hover': `linear-gradient(180deg, ${lightHex(500)} 0%, ${lightHex(600)} 100%)`
    })
    rules.push(rule(`${LIGHT} ${CONSOLE_SCOPE}`, {
      '--signal-accent': lightPrimary,
      '--signal-command': lightPrimary,
      '--signal-command-hover': lightHex(700),
      '--signal-sakura': lightHex(500),
      '--signal-hero-mark': lightPrimary
    }))
    rules.push(rule(`${DARK} ${CONSOLE_SCOPE}`, {
      '--signal-accent': darkPrimary,
      '--signal-on-accent': 'var(--ui-text-inverted)',
      '--signal-accent-soft': darkRgb(400, 0.13),
      '--signal-command': darkPrimary,
      '--signal-command-text': 'var(--ui-text-inverted)',
      '--signal-command-hover': darkHex(300),
      '--signal-nav-active': 'var(--ui-bg-elevated)',
      '--signal-nav-active-text': 'var(--ui-text-highlighted)',
      '--signal-nav-brand': 'var(--ui-text-highlighted)',
      '--signal-hero-mark': darkPrimary,
      '--signal-sakura': darkPrimary
    }))
  } else {
    Object.assign(light, scale('--c-primary', neutral, paletteRgbChannels))
    Object.assign(dark, scale('--c-primary', neutral, paletteRgbChannels))
    rules.push(rule(`${LIGHT} ${CONSOLE_SCOPE}`, {
      '--signal-accent': paletteHex(neutral, 800),
      '--signal-command': paletteHex(neutral, 800),
      '--signal-command-hover': paletteHex(neutral, 700),
      '--signal-sakura': paletteHex(neutral, 500),
      '--signal-hero-mark': paletteHex(neutral, 800)
    }))
    rules.push(rule(`${DARK} ${CONSOLE_SCOPE}`, {
      '--signal-accent': '#e6e6e9',
      '--signal-on-accent': 'var(--ui-text-inverted)',
      '--signal-accent-soft': 'rgb(230 230 233 / 0.11)',
      '--signal-command': '#e6e6e9',
      '--signal-command-text': 'var(--ui-text-inverted)',
      '--signal-command-hover': '#ffffff',
      '--signal-nav-active': 'var(--ui-bg-elevated)',
      '--signal-nav-active-text': 'var(--ui-text-highlighted)',
      '--signal-nav-brand': 'var(--ui-text-highlighted)',
      '--signal-hero-mark': 'var(--ui-text-highlighted)',
      '--signal-sakura': 'var(--ui-text)'
    }))
  }
  rules.unshift(rule(LIGHT, light), rule(DARK, dark))
  if (fontStack) rules.push(`html:root,html:root ${CONSOLE_SCOPE}{font-family:var(--font-sans);}`)
  return rules.join('\n')
}
const standaloneTheme = ref<SiteThemeSettings>({ ...DEFAULT_SITE_THEME })
const standaloneVisitorMode = ref<ThemeMode | null>(savedVisitorMode())

function currentTheme() {
  const runtime = getAppRuntimeContext()
  return runtime ? (runtime.siteTheme ??= ref({ ...DEFAULT_SITE_THEME })) : standaloneTheme
}

function currentVisitorMode() {
  const runtime = getAppRuntimeContext()
  return runtime ? (runtime.visitorMode ??= ref<ThemeMode | null>(savedVisitorMode())) : standaloneVisitorMode
}

function writeTheme(theme: SiteThemeSettings): void {
  if (typeof document === 'undefined') return
  const css = buildSiteThemeCss(theme)
  let style = document.getElementById(SITE_THEME_STYLE_ID)
  if (!(style instanceof HTMLStyleElement)) {
    style?.remove()
    style = document.createElement('style')
    style.id = SITE_THEME_STYLE_ID
    document.head.appendChild(style)
  }
  if (style.textContent === css) return
  style.textContent = css
  if (theme.theme_neutral !== DEFAULT_SITE_THEME.theme_neutral && lastSyncedDark !== null) {
    scheduleResolvedThemeColorSync(lastSyncedDark)
  }
}

/** The visitor's own choice, kept in localStorage "theme"; null means none yet. */
function savedVisitorMode(): ThemeMode | null {
  try {
    const saved = localStorage.getItem('theme')
    return saved === 'light' || saved === 'dark' || saved === 'system' ? saved : null
  } catch {
    return null
  }
}

const DARK_QUERY = '(prefers-color-scheme: dark)'

/**
 * The browser chrome takes its colour from `theme-color`, and the console is class-themed
 * (`.dark` on <html>) rather than following the OS, so the two `prefers-color-scheme` tags in
 * index.html are only a first-paint guess. Write the known default colour synchronously without
 * forcing a style recalculation, and only resolve tinted `--app-page-bg` asynchronously in rAF
 * when the admin picked a non-default neutral palette.
 */
const DEFAULT_THEME_COLOR_LIGHT = '#f6f6f7'
const DEFAULT_THEME_COLOR_DARK = '#090909'
let lastSyncedDark: boolean | null = null
let themeColorRafId = 0

function writeThemeColorMeta(color: string): void {
  if (typeof document === 'undefined') return
  let tags = document.querySelectorAll<HTMLMetaElement>('meta[name="theme-color"]')
  if (tags.length === 0) {
    const tag = document.createElement('meta')
    tag.name = 'theme-color'
    document.head.appendChild(tag)
    tags = document.querySelectorAll<HTMLMetaElement>('meta[name="theme-color"]')
  }
  tags.forEach((tag) => {
    if (tag.content !== color) tag.content = color
  })
}

function scheduleResolvedThemeColorSync(expectedDark: boolean): void {
  if (typeof document === 'undefined' || typeof requestAnimationFrame !== 'function') return
  if (themeColorRafId && typeof cancelAnimationFrame === 'function') {
    cancelAnimationFrame(themeColorRafId)
  }
  themeColorRafId = requestAnimationFrame(() => {
    themeColorRafId = 0
    if (typeof document === 'undefined') return
    if (document.documentElement.classList.contains('dark') !== expectedDark) return
    const resolved = getComputedStyle(document.documentElement).getPropertyValue('--app-page-bg').trim()
    if (resolved) writeThemeColorMeta(resolved)
  })
}

export function syncThemeColor(darkMode?: boolean): void {
  if (typeof document === 'undefined') return
  const dark = darkMode ?? document.documentElement.classList.contains('dark')
  lastSyncedDark = dark
  const fallback = dark ? DEFAULT_THEME_COLOR_DARK : DEFAULT_THEME_COLOR_LIGHT
  writeThemeColorMeta(fallback)
  if (currentTheme().value.theme_neutral !== DEFAULT_SITE_THEME.theme_neutral) {
    scheduleResolvedThemeColorSync(dark)
  }
}

function systemPrefersDark(): boolean {
  return typeof window !== 'undefined' && typeof window.matchMedia === 'function' && window.matchMedia(DARK_QUERY).matches
}

function modeIsDark(mode: ThemeMode): boolean {
  return mode === 'system' ? systemPrefersDark() : mode === 'dark'
}

/**
 * A visitor's own choice (localStorage "theme": light, dark or system) wins over
 * the site default mode; "system" follows the operating system.
 */
export function resolveSiteThemeDark(theme: SiteThemeSettings): boolean {
  return modeIsDark(savedVisitorMode() ?? theme.theme_default_mode)
}

// Mirror of the real `dark` class on <html>, so toggles show the mode actually in
// force, whoever set it (startup, a preview, or a page with its own toggle).
const htmlDark = ref(typeof document !== 'undefined' && document.documentElement.classList.contains('dark'))
let colorModeWatched = false

// A switch the visitor asks for cross-fades the whole page with the View Transitions API: the browser
// freezes the old frame, the class flips once behind it, and only a soft fade of the new frame runs on the
// compositor. The earlier path animated colours element by element while the sakura canvas and every chart
// repainted each frame, all on the main thread. Browsers without the API, and visitors who asked for reduced
// motion, keep that earlier path.
type ViewTransitionLike = { ready: Promise<unknown>; finished: Promise<unknown> }
type ViewTransitionDocument = Document & { startViewTransition?: (update: () => Promise<void>) => ViewTransitionLike }

let activeTransitions = 0
// Where the latest request is heading. While a transition is in flight the class on <html> is still the old
// one, so a quick second click flips relative to this instead of collapsing into the first.
let requestedDark: boolean | null = null
let instantSwitchRafId = 0
let instantSwitchInnerRafId = 0

function clearInstantSwitchRaf(): void {
  if (typeof cancelAnimationFrame === 'function') {
    if (instantSwitchRafId) cancelAnimationFrame(instantSwitchRafId)
    if (instantSwitchInnerRafId) cancelAnimationFrame(instantSwitchInnerRafId)
  }
  instantSwitchRafId = 0
  instantSwitchInnerRafId = 0
}

function prefersReducedMotion(): boolean {
  return document.documentElement.classList.contains('motion-reduce') ||
    (typeof window.matchMedia === 'function' && window.matchMedia('(prefers-reduced-motion: reduce)').matches)
}

function applyDarkClass(dark: boolean): void {
  document.documentElement.classList.toggle('dark', dark)
  htmlDark.value = dark
  if (dark !== lastSyncedDark) syncThemeColor(dark)
}

/**
 * Fallback / reduced-motion instant switch: suppresses persistent per-element transitions for the
 * switched paint frame via `data-theme-switching`, then clears the attribute on the following frame
 * so 370+ elements never run overlapping 150ms transitions on the main thread.
 */
function applyDarkInstant(dark: boolean): void {
  const root = document.documentElement
  clearInstantSwitchRaf()
  root.setAttribute(THEME_SWITCHING_ATTR, '')
  applyDarkClass(dark)
  if (typeof requestAnimationFrame === 'function') {
    // rAF 1 fires before Frame 1 paints; rAF 2 fires after Frame 1 has painted with transitions suppressed.
    instantSwitchRafId = requestAnimationFrame(() => {
      instantSwitchRafId = 0
      instantSwitchInnerRafId = requestAnimationFrame(() => {
        instantSwitchInnerRafId = 0
        if (activeTransitions === 0) root.removeAttribute(THEME_SWITCHING_ATTR)
      })
    })
  } else if (activeTransitions === 0) {
    root.removeAttribute(THEME_SWITCHING_ATTR)
  }
}

function effectiveDark(): boolean {
  if (typeof document === 'undefined') return false
  return activeTransitions > 0 && requestedDark !== null ? requestedDark : document.documentElement.classList.contains('dark')
}

function startSwitch(doc: ViewTransitionDocument, dark: boolean): boolean {
  const root = document.documentElement
  clearInstantSwitchRaf()
  activeTransitions++
  let transition: ViewTransitionLike
  try {
    transition = doc.startViewTransition!(async () => {
      // Set the switching marker in the same frame as `.dark` so capturing the old snapshot
      // incurs zero full-tree style invalidation beforehand.
      if (activeTransitions > 0) root.setAttribute(THEME_SWITCHING_ATTR, '')
      applyDarkClass(requestedDark ?? dark)
      // Let Vue render the new icons and chart colours before the browser captures the new frame.
      await nextTick()
    })
  } catch {
    activeTransitions = Math.max(0, activeTransitions - 1)
    return false
  }
  const settle = () => {
    activeTransitions = Math.max(0, activeTransitions - 1)
    // A superseded transition settles too; the marker stays until the latest one is done.
    if (activeTransitions === 0) root.removeAttribute(THEME_SWITCHING_ATTR)
  }
  transition.ready.catch(() => {}) // a skipped transition rejects with AbortError
  transition.finished.then(settle, settle)
  return true
}

function setDark(dark: boolean, animate = false): void {
  if (typeof document === 'undefined') return
  const inFlight = activeTransitions > 0
  const wasDark = effectiveDark()
  requestedDark = dark
  if (wasDark === dark) {
    if (!inFlight) applyDarkClass(dark) // keeps the mirror in step when the class was edited elsewhere
    return
  }
  const doc = document as ViewTransitionDocument
  if (animate) {
    if (typeof doc.startViewTransition === 'function' && !prefersReducedMotion() && startSwitch(doc, dark)) return
    applyDarkInstant(dark)
    return
  }
  applyDarkClass(dark)
}

function watchColorMode(): void {
  if (colorModeWatched || typeof document === 'undefined') return
  colorModeWatched = true
  const root = document.documentElement
  htmlDark.value = root.classList.contains('dark')
  if (htmlDark.value !== lastSyncedDark) syncThemeColor(htmlDark.value)
  if (typeof MutationObserver === 'function') {
    new MutationObserver(() => {
      const dark = root.classList.contains('dark')
      if (dark === htmlDark.value && dark === lastSyncedDark) return
      htmlDark.value = dark
      if (dark !== lastSyncedDark) syncThemeColor(dark)
    }).observe(root, { attributes: true, attributeFilter: ['class'] })
  }
  // With "system" in force, follow the OS switching between light and dark.
  const query = typeof window.matchMedia === 'function' ? window.matchMedia(DARK_QUERY) : null
  query?.addEventListener?.('change', () => {
    if ((savedVisitorMode() ?? currentTheme().value.theme_default_mode) === 'system') setDark(systemPrefersDark(), true)
  })
}

export interface ApplySiteThemeOptions {
  /**
   * Also set the html.dark class: the visitor's saved choice, else theme_default_mode.
   * Use at startup and when the site default mode changes, not for every refresh.
   */
  colorMode?: boolean
}

/** Applies and remembers the site theme, e.g. from appStore.cachedPublicSettings. */
export function applySiteTheme(input: unknown, options: ApplySiteThemeOptions = {}): SiteThemeSettings {
  const theme = normalizeSiteTheme(input)
  currentTheme().value = theme
  writeTheme(theme)
  if (options.colorMode) {
    watchColorMode()
    currentVisitorMode().value = savedVisitorMode()
    setDark(resolveSiteThemeDark(theme))
  }
  return theme
}

/** Live preview: writes the CSS without changing the remembered theme. */
export function previewSiteTheme(input: unknown): SiteThemeSettings {
  const theme = normalizeSiteTheme(input)
  writeTheme(theme)
  return theme
}

/** Live preview of a default mode, ignoring the visitor's saved toggle. */
export function previewSiteThemeMode(mode: unknown): void {
  setDark(modeIsDark(pick(THEME_MODE_OPTIONS, mode, DEFAULT_SITE_THEME.theme_default_mode)), true)
}

/** Undoes previews by re-applying the remembered theme. */
export function restoreSiteTheme(options: ApplySiteThemeOptions = {}): SiteThemeSettings {
  return applySiteTheme(currentTheme().value, options)
}

export function useSiteTheme() {
  return {
    theme: readonly(currentTheme()),
    apply: applySiteTheme,
    preview: previewSiteTheme,
    previewMode: previewSiteThemeMode,
    restore: restoreSiteTheme
  }
}

/** Saves the visitor's light / dark / system choice and applies it at once. */
export function setColorModePreference(mode: ThemeMode): void {
  const next = pick(THEME_MODE_OPTIONS, mode, DEFAULT_SITE_THEME.theme_default_mode)
  try {
    localStorage.setItem('theme', next)
    document.cookie = `theme=${next}; Path=/; SameSite=Lax; Max-Age=31536000`
  } catch {
    // Private mode: the choice still applies to this page.
  }
  currentVisitorMode().value = next
  setDark(modeIsDark(next), true)
}

/** Flips whatever mode is in force now (read from <html>, or the pending target of a switch under way) and saves the result. */
export function toggleColorMode(): void {
  setColorModePreference(effectiveDark() ? 'light' : 'dark')
}

/**
 * Visitor color mode for toggles and menus. `isDark` follows the real `dark` class
 * on <html>; `preference` is the saved choice, or the site default when none.
 */
export function useSiteColorMode() {
  watchColorMode()
  // Pages with their own toggle write localStorage directly; pick that up here.
  currentVisitorMode().value = savedVisitorMode()
  return {
    isDark: readonly(htmlDark),
    preference: computed<ThemeMode>(() => currentVisitorMode().value ?? currentTheme().value.theme_default_mode),
    setPreference: setColorModePreference,
    toggle: toggleColorMode
  }
}
