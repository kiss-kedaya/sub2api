/**
 * Curated per-icon lazy loaders for Track B (`<Icon animated />`).
 *
 * Kept as explicit static `import()` entries in a plain ESM file paired with
 * `animatedIconLoaders.d.ts` so:
 *   1. Rollup tree-shakes unused icons and emits tiny on-demand chunks only for
 *      high-frequency interactive affordances (sidebar, topbar, primary CTAs, empty/dialog headers).
 *   2. `vue-tsc` never instantiates dozens of `kubai-icons-vue` component types across the app.
 */
export const ANIMATED_ICON_LOADERS = {
  bell: () => import('kubai-icons-vue/line/icons/bell'),
  book: () => import('kubai-icons-vue/line/icons/book'),
  'chart-bar': () => import('kubai-icons-vue/line/icons/chart-bar'),
  check: () => import('kubai-icons-vue/line/icons/check'),
  'circle-alert': () => import('kubai-icons-vue/line/icons/circle-alert'),
  'circle-check': () => import('kubai-icons-vue/line/icons/circle-check'),
  'circle-x': () => import('kubai-icons-vue/line/icons/circle-x'),
  cloud: () => import('kubai-icons-vue/line/icons/cloud'),
  copy: () => import('kubai-icons-vue/line/icons/copy'),
  'credit-card': () => import('kubai-icons-vue/line/icons/credit-card'),
  database: () => import('kubai-icons-vue/line/icons/database'),
  download: () => import('kubai-icons-vue/line/icons/download'),
  eye: () => import('kubai-icons-vue/line/icons/eye'),
  'eye-off': () => import('kubai-icons-vue/line/icons/eye-off'),
  flame: () => import('kubai-icons-vue/line/icons/flame'),
  gift: () => import('kubai-icons-vue/line/icons/gift'),
  globe: () => import('kubai-icons-vue/line/icons/globe'),
  home: () => import('kubai-icons-vue/line/icons/home'),
  inbox: () => import('kubai-icons-vue/line/icons/inbox'),
  key: () => import('kubai-icons-vue/line/icons/key'),
  lightbulb: () => import('kubai-icons-vue/line/icons/lightbulb'),
  lock: () => import('kubai-icons-vue/line/icons/lock'),
  mail: () => import('kubai-icons-vue/line/icons/mail'),
  'message-circle': () => import('kubai-icons-vue/line/icons/message-circle'),
  moon: () => import('kubai-icons-vue/line/icons/moon'),
  pencil: () => import('kubai-icons-vue/line/icons/pencil'),
  play: () => import('kubai-icons-vue/line/icons/play'),
  plus: () => import('kubai-icons-vue/line/icons/plus'),
  'rotate-cw': () => import('kubai-icons-vue/line/icons/rotate-cw'),
  search: () => import('kubai-icons-vue/line/icons/search'),
  server: () => import('kubai-icons-vue/line/icons/server'),
  settings: () => import('kubai-icons-vue/line/icons/settings'),
  shield: () => import('kubai-icons-vue/line/icons/shield'),
  sparkles: () => import('kubai-icons-vue/line/icons/sparkles'),
  sun: () => import('kubai-icons-vue/line/icons/sun'),
  terminal: () => import('kubai-icons-vue/line/icons/terminal'),
  trash: () => import('kubai-icons-vue/line/icons/trash'),
  'triangle-alert': () => import('kubai-icons-vue/line/icons/triangle-alert'),
  upload: () => import('kubai-icons-vue/line/icons/upload'),
  user: () => import('kubai-icons-vue/line/icons/user'),
  users: () => import('kubai-icons-vue/line/icons/users'),
  wallet: () => import('kubai-icons-vue/line/icons/wallet'),
  zap: () => import('kubai-icons-vue/line/icons/zap'),
}
