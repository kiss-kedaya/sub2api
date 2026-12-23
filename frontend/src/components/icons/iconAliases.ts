/**
 * Single source of truth for icon aliasing, Nuxt UI default icon overrides,
 * and explicit non-Kubai fallbacks (brand icons / true Kubai omissions).
 *
 * Track A (default): offline static `kubai:*` Iconify collection built from
 * `kubai-icons/line` via `frontend/scripts/build-kubai-collection.mjs`.
 * Track B (opt-in `animated` prop): per-icon lazy `kubai-icons-vue/line/icons/*`.
 */

/** All 85 legacy `<Icon name="..." />` keys mapped 1:1 to `kubai-icons/line` names. */
export const LEGACY_ICON_ALIASES = {
  // Actions
  play: 'play',
  refresh: 'rotate-cw',
  edit: 'pencil',
  trash: 'trash',
  plus: 'plus',
  search: 'search',
  more: 'more-horizontal',

  // Status & Info
  chart: 'chart-bar',
  clock: 'clock',
  link: 'link',
  sync: 'sync',

  // Navigation
  chevronDown: 'chevron-down',
  chevronRight: 'chevron-right',
  chevronLeft: 'chevron-left',

  // UI Elements
  check: 'check',
  x: 'x',
  eye: 'eye',
  eyeOff: 'eye-off',
  cog: 'settings',
  grid: 'grid',
  chat: 'message-circle',
  lightbulb: 'lightbulb',

  // Navigation & Arrows
  arrowRight: 'arrow-right',
  arrowLeft: 'arrow-left',
  arrowUp: 'arrow-up',
  arrowDown: 'arrow-down',
  arrowsUpDown: 'arrow-up-down',
  chevronUp: 'chevron-up',
  externalLink: 'external-link',

  // Status & Indicators
  checkCircle: 'circle-check',
  xCircle: 'circle-x',
  exclamationCircle: 'circle-alert',
  exclamationTriangle: 'triangle-alert',
  trophy: 'trophy',
  infoCircle: 'info',
  questionCircle: 'circle-help',

  // User & Account
  user: 'user',
  userCircle: 'user-round',
  userPlus: 'user-plus',
  users: 'users',

  // Files & Documents
  document: 'file-text',
  clipboard: 'clipboard',
  copy: 'copy',
  inbox: 'inbox',

  // Actions (secondary)
  download: 'download',
  upload: 'upload',
  filter: 'filter',
  globe: 'globe',
  sort: 'sort',

  // Security
  key: 'key',
  lock: 'lock',
  shield: 'shield',

  // UI Elements (secondary)
  menu: 'menu',
  calendar: 'calendar',
  home: 'home',
  computerDesktop: 'monitor',
  devicePhoneMobile: 'smartphone',
  terminal: 'terminal',
  gift: 'gift',
  creditCard: 'credit-card',
  wallet: 'wallet',
  mail: 'mail',

  // Data & Analytics
  chartBar: 'chart-bar',
  trendingUp: 'trending-up',
  database: 'database',
  cube: 'cube',

  // Notification
  bell: 'bell',

  // Misc
  bolt: 'zap',
  sparkles: 'sparkles',
  cloud: 'cloud',
  server: 'server',
  sun: 'sun',
  moon: 'moon',
  book: 'book',
  dollar: 'currency-dollar',
  ban: 'ban',
  login: 'log-in',
  swap: 'arrow-left-right',
  beaker: 'beaker',
  cpu: 'cpu',
  chatBubble: 'message-square',
  calculator: 'calculator',
  fire: 'flame',
  badge: 'badge',
  brain: 'brain',
} as const

export type LegacyIconName = keyof typeof LEGACY_ICON_ALIASES

/**
 * Semantic 1:1 aliases for Lucide / MDI icon names that differ from `kubai-icons/line`.
 * Used by both runtime `<Icon>` resolution and `scripts/build-kubai-collection.mjs`.
 */
export const LUCIDE_TO_KUBAI_ALIASES = {
  'alert-circle': 'circle-alert',
  'alert-octagon': 'octagon-alert',
  'alert-triangle': 'triangle-alert',
  'arrow-down-wide-narrow': 'arrow-down',
  'arrow-up-narrow-wide': 'arrow-up',
  'badge-check': 'badge-verified',
  'banknote-arrow-up': 'banknote',
  'bar-chart-2': 'chart-bar',
  'bar-chart-3': 'chart-bar-increasing',
  box: 'cube',
  'chart-column': 'chart-column-increasing',
  'chart-no-axes-column': 'chart-bar',
  'check-circle': 'circle-check',
  'check-circle-2': 'circle-check',
  'circle-check-big': 'circle-check',
  'circle-dollar-sign': 'currency-dollar',
  'clock-3': 'clock',
  'code-2': 'code',
  cog: 'settings',
  'columns-3': 'columns',
  'copy-check': 'clipboard-check',
  ellipsis: 'more-horizontal',
  'ellipsis-vertical': 'more-vertical',
  'file-check-2': 'file-check',
  'file-clock': 'history',
  'file-edit': 'notebook-pen',
  'file-pen-line': 'notebook-pen',
  'file-plus-2': 'file-plus',
  'filter-x': 'list-x',
  'flask-conical': 'flask',
  'folder-tree': 'folders',
  'funnel-x': 'funnel',
  house: 'home',
  'keyboard-return': 'corner-down-left',
  'life-buoy': 'lifebuoy',
  'line-chart': 'chart-line',
  'list-filter': 'filter',
  'list-filter-x': 'list-x',
  'loader-2': 'loader-circle',
  'maximize-2': 'maximize',
  'minimize-2': 'minimize',
  'minus-circle': 'circle-minus',
  'pause-circle': 'circle-pause',
  'plus-circle': 'circle-plus',
  'receipt-text': 'receipt',
  'refresh-ccw': 'rotate-ccw',
  'refresh-cw': 'rotate-cw',
  'repeat-2': 'repeat',
  'scroll-text': 'scroll',
  'server-cog': 'server',
  'server-off': 'cloud-off',
  'settings-2': 'settings',
  'sliders-horizontal': 'sliders',
  'ticket-plus': 'ticket',
  'toggle-right': 'toggle',
  'trash-2': 'trash',
  unlock: 'lock-open',
  'wallet-minimal': 'wallet',
  'wand-2': 'wand-sparkles',
  'x-circle': 'circle-x',
} as const

/**
 * Explicit fallbacks for icons absent from `kubai-icons/line`:
 * - `github`: brand icon (UI brand surfaces stay on dedicated brand SVGs)
 * - `gavel`: legal/moderation symbol not present in `kubai-icons/line`
 */
export const LUCIDE_FALLBACK_ICONS = {
  gavel: 'lucide:gavel',
  github: 'lucide:github',
} as const

/** All 43 `@nuxt/ui` built-in `defaultIcons` switched to the offline `kubai` collection. */
export const NUXT_UI_KUBAI_ICONS = {
  arrowDown: 'i-kubai-arrow-down',
  arrowLeft: 'i-kubai-arrow-left',
  arrowRight: 'i-kubai-arrow-right',
  arrowUp: 'i-kubai-arrow-up',
  caution: 'i-kubai-circle-alert',
  check: 'i-kubai-check',
  chevronDoubleLeft: 'i-kubai-chevrons-left',
  chevronDoubleRight: 'i-kubai-chevrons-right',
  chevronDown: 'i-kubai-chevron-down',
  chevronLeft: 'i-kubai-chevron-left',
  chevronRight: 'i-kubai-chevron-right',
  chevronUp: 'i-kubai-chevron-up',
  close: 'i-kubai-x',
  copy: 'i-kubai-copy',
  copyCheck: 'i-kubai-clipboard-check',
  dark: 'i-kubai-moon',
  drag: 'i-kubai-grip-vertical',
  ellipsis: 'i-kubai-more-horizontal',
  error: 'i-kubai-circle-x',
  external: 'i-kubai-arrow-up-right',
  eye: 'i-kubai-eye',
  eyeOff: 'i-kubai-eye-off',
  file: 'i-kubai-file',
  folder: 'i-kubai-folder',
  folderOpen: 'i-kubai-folder-open',
  hash: 'i-kubai-hash',
  info: 'i-kubai-info',
  light: 'i-kubai-sun',
  loading: 'i-kubai-loader-circle',
  menu: 'i-kubai-menu',
  minus: 'i-kubai-minus',
  panelClose: 'i-kubai-panel-left-close',
  panelOpen: 'i-kubai-panel-left-open',
  plus: 'i-kubai-plus',
  reload: 'i-kubai-rotate-ccw',
  search: 'i-kubai-search',
  stop: 'i-kubai-square',
  star: 'i-kubai-star',
  success: 'i-kubai-circle-check',
  system: 'i-kubai-monitor',
  tip: 'i-kubai-lightbulb',
  upload: 'i-kubai-upload',
  warning: 'i-kubai-triangle-alert',
} as const

export type IconName = LegacyIconName | (string & {})

export interface ResolvedIcon {
  /** Iconify identifier ready for `<IconifyIcon :icon="..." />`, e.g. `kubai:rotate-cw` or `lucide:gavel`. */
  iconifyName: string
  /** Canonical `kubai-icons/line` kebab name, or `null` when explicitly falling back to Lucide. */
  kubaiName: string | null
  /** True when explicitly routed to a bundled Lucide fallback instead of Kubai. */
  isFallback: boolean
}

function toKebabCase(value: string): string {
  return value.replace(/([a-z0-9])([A-Z])/g, '$1-$2').toLowerCase()
}

/**
 * Resolves any supported icon identifier (legacy camelCase, kebab-case, `i-kubai-*`,
 * `kubai:*`, `i-lucide-*`, `lucide:*`, `i-mdi-*`) to its canonical offline Iconify ID.
 */
export function resolveIcon(rawName: string): ResolvedIcon {
  const trimmed = rawName.trim()
  if (!trimmed) {
    return { iconifyName: 'kubai:circle-help', kubaiName: 'circle-help', isFallback: false }
  }

  if (Object.prototype.hasOwnProperty.call(LEGACY_ICON_ALIASES, trimmed)) {
    const kubaiName = LEGACY_ICON_ALIASES[trimmed as LegacyIconName]
    return { iconifyName: `kubai:${kubaiName}`, kubaiName, isFallback: false }
  }

  const stripped = trimmed
    .replace(/^i-kubai-/, '')
    .replace(/^kubai:/, '')
    .replace(/^i-lucide-/, '')
    .replace(/^lucide:/, '')
    .replace(/^i-mdi-/, '')
    .replace(/^mdi:/, '')

  if (Object.prototype.hasOwnProperty.call(LEGACY_ICON_ALIASES, stripped)) {
    const kubaiName = LEGACY_ICON_ALIASES[stripped as LegacyIconName]
    return { iconifyName: `kubai:${kubaiName}`, kubaiName, isFallback: false }
  }

  const normalized = toKebabCase(stripped)

  if (Object.prototype.hasOwnProperty.call(LUCIDE_FALLBACK_ICONS, normalized)) {
    return {
      iconifyName: LUCIDE_FALLBACK_ICONS[normalized as keyof typeof LUCIDE_FALLBACK_ICONS],
      kubaiName: null,
      isFallback: true,
    }
  }

  const aliased = Object.prototype.hasOwnProperty.call(LUCIDE_TO_KUBAI_ALIASES, normalized)
    ? LUCIDE_TO_KUBAI_ALIASES[normalized as keyof typeof LUCIDE_TO_KUBAI_ALIASES]
    : normalized

  return {
    iconifyName: `kubai:${aliased}`,
    kubaiName: aliased,
    isFallback: false,
  }
}
