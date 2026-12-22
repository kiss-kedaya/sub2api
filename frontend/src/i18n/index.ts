import { createI18n } from 'vue-i18n'
import type { Router } from 'vue-router'
import { getAppRuntimeContext } from '@runtime/context'
import { registerGlobalErrorTranslator } from '@/utils/ticketErrors'
import { registerStepUpTranslator } from '@/utils/stepUpErrors'
import { registerPasskeyTranslator } from '@/utils/passkeyErrors'
import {
  registerLocaleScopeLoadedChecker,
  registerLocaleScopeLoader,
  type LocaleScope
} from './scopes'

export type { LocaleScope } from './scopes'

type LocaleCode = 'en' | 'zh'

type LocaleMessages = Record<string, any>

const LOCALE_KEY = 'app_locale'
const DEFAULT_LOCALE: LocaleCode = 'en'

const coreLocaleLoaders: Record<LocaleCode, () => Promise<{ default: LocaleMessages }>> = {
  en: () => import('./locales/en/core'),
  zh: () => import('./locales/zh/core')
}

const scopeLocaleLoaders: Record<LocaleScope, Record<LocaleCode, () => Promise<{ default: LocaleMessages }>>> = {
  console: {
    en: () => import('./locales/en/consoleLazy'),
    zh: () => import('./locales/zh/consoleLazy')
  },
  docs: {
    en: () => import('./locales/en/docsLazy'),
    zh: () => import('./locales/zh/docsLazy')
  },
  monitor: {
    en: () => import('./locales/en/monitorLazy'),
    zh: () => import('./locales/zh/monitorLazy')
  },
  partnerNav: {
    en: () => import('./locales/en/partnerNavLazy'),
    zh: () => import('./locales/zh/partnerNavLazy')
  },
  payout: {
    en: () => import('./locales/en/payoutWithdrawals'),
    zh: () => import('./locales/zh/payoutWithdrawals')
  },
  admin: {
    en: () => import('./locales/en/adminLazy'),
    zh: () => import('./locales/zh/adminLazy')
  },
  subsiteAdmin: {
    en: () => import('./locales/en/subsiteAdminLazy'),
    zh: () => import('./locales/zh/subsiteAdminLazy')
  },
  setup: {
    en: () => import('./locales/en/setup'),
    zh: () => import('./locales/zh/setup')
  }
}

function isLocaleCode(value: string): value is LocaleCode {
  return value === 'en' || value === 'zh'
}

function getDefaultLocale(): LocaleCode {
  if (typeof window === 'undefined') return 'zh'
  const saved = localStorage.getItem(LOCALE_KEY)
  if (saved && isLocaleCode(saved)) {
    return saved
  }

  const browserLang = navigator.language.toLowerCase()
  if (browserLang.startsWith('zh')) {
    return 'zh'
  }

  return DEFAULT_LOCALE
}

export function createAppI18n(locale: LocaleCode = getDefaultLocale()) {
  return createI18n({
  legacy: false,
  locale,
  fallbackLocale: DEFAULT_LOCALE,
  messages: {},
  // 禁用 HTML 消息警告 - 引导步骤使用富文本内容（driver.js 支持 HTML）
  // 这些内容是内部定义的，不存在 XSS 风险
  warnHtmlMessage: false
  })
}

const standaloneI18n = createAppI18n()
// Existing utilities can keep importing i18n, without retaining one user's locale
// in another server request. Nuxt installs a fresh instance per application.
export const i18n = new Proxy(standaloneI18n, {
  get(_target, key) {
    const instance = getAppRuntimeContext()?.i18n ?? standaloneI18n
    return Reflect.get(instance, key, instance)
  }
})

// Step-up 2FA error copy lives in the shared i18n bundle (stepUp.*) instead of
// being hard-coded per page; the API client and apiError helpers ask this
// translator to localize STEP_UP_* codes before they reach a toast.
registerStepUpTranslator((key) => {
  const composer = i18n.global as unknown as {
    te?: (key: string) => boolean
    t: (key: string) => string
  }
  if (composer.te && !composer.te(key)) return undefined
  const text = composer.t(key)
  return typeof text === 'string' && text !== key ? text : undefined
})

registerPasskeyTranslator((key) => {
  const composer = i18n.global as unknown as {
    te?: (key: string) => boolean
    t: (key: string) => string
  }
  if (composer.te && !composer.te(key)) return undefined
  const text = composer.t(key)
  return typeof text === 'string' && text !== key ? text : undefined
})

registerGlobalErrorTranslator((key, params) => {
  const composer = i18n.global as unknown as {
    te?: (key: string) => boolean
    t: (key: string, params?: Record<string, unknown>) => string
  }
  if (composer.te && !composer.te(key)) return undefined
  const text = params ? composer.t(key, params) : composer.t(key)
  return typeof text === 'string' && text !== key ? text : undefined
})

interface InstanceLocaleState {
  loadedCore: Set<LocaleCode>
  loadedScopes: Map<LocaleCode, Set<LocaleScope>>
  activeScopes: Set<LocaleScope>
  inflight: Map<string, Promise<void>>
  localeSwitchSeq: number
}

const instanceLocaleStates = new WeakMap<object, InstanceLocaleState>()

function getInstanceState(instance: object): InstanceLocaleState {
  let state = instanceLocaleStates.get(instance)
  if (!state) {
    state = {
      loadedCore: new Set(),
      loadedScopes: new Map(),
      activeScopes: new Set(),
      inflight: new Map(),
      localeSwitchSeq: 0
    }
    instanceLocaleStates.set(instance, state)
  }
  return state
}

function cloneLocaleMessages(value: unknown): unknown {
  if (Array.isArray(value)) {
    return value.map(cloneLocaleMessages)
  }
  if (value && typeof value === 'object') {
    const out: Record<string, unknown> = {}
    for (const [key, child] of Object.entries(value as Record<string, unknown>)) {
      out[key] = cloneLocaleMessages(child)
    }
    return out
  }
  return value
}

function prepareLocaleMessages(messages: LocaleMessages): LocaleMessages {
  // vue-i18n's mergeLocaleMessage deep-copies into its internal store without mutating
  // the source module object, so only SSR needs defensive per-request cloning.
  return typeof window === 'undefined' ? (cloneLocaleMessages(messages) as LocaleMessages) : messages
}

async function loadCoreLocale(instance: typeof standaloneI18n, state: InstanceLocaleState, locale: LocaleCode): Promise<void> {
  if (state.loadedCore.has(locale)) return
  const inflightKey = `core:${locale}`
  const existing = state.inflight.get(inflightKey)
  if (existing) return existing

  const task = (async () => {
    const module = await coreLocaleLoaders[locale]()
    instance.global.mergeLocaleMessage(locale, prepareLocaleMessages(module.default))
    state.loadedCore.add(locale)
  })()

  state.inflight.set(inflightKey, task)
  try {
    await task
  } finally {
    if (state.inflight.get(inflightKey) === task) {
      state.inflight.delete(inflightKey)
    }
  }
}

async function loadSingleScope(
  instance: typeof standaloneI18n,
  state: InstanceLocaleState,
  locale: LocaleCode,
  scope: LocaleScope
): Promise<void> {
  let loadedForLocale = state.loadedScopes.get(locale)
  if (!loadedForLocale) {
    loadedForLocale = new Set()
    state.loadedScopes.set(locale, loadedForLocale)
  }
  if (loadedForLocale.has(scope)) return

  const inflightKey = `scope:${scope}:${locale}`
  const existing = state.inflight.get(inflightKey)
  if (existing) return existing

  const task = (async () => {
    const module = await scopeLocaleLoaders[scope][locale]()
    instance.global.mergeLocaleMessage(locale, prepareLocaleMessages(module.default))
    loadedForLocale!.add(scope)
  })()

  state.inflight.set(inflightKey, task)
  try {
    await task
  } finally {
    if (state.inflight.get(inflightKey) === task) {
      state.inflight.delete(inflightKey)
    }
  }
}

export function hasLoadedLocaleScopes(scopes: LocaleScope[], locale: LocaleCode = getLocale()): boolean {
  if (scopes.length === 0) return true
  const instance = getAppRuntimeContext()?.i18n ?? standaloneI18n
  const state = getInstanceState(instance)
  const loadedForLocale = state.loadedScopes.get(locale)
  if (!loadedForLocale) return false
  for (const scope of scopes) {
    if (!loadedForLocale.has(scope)) return false
  }
  return true
}

export async function loadLocaleScopes(scopes: LocaleScope[], locale: LocaleCode = getLocale()): Promise<void> {
  if (scopes.length === 0) return
  const instance = getAppRuntimeContext()?.i18n ?? standaloneI18n
  const state = getInstanceState(instance)
  const loadedForLocale = state.loadedScopes.get(locale)
  const missing: LocaleScope[] = []
  for (const scope of scopes) {
    state.activeScopes.add(scope)
    if (!loadedForLocale?.has(scope)) {
      missing.push(scope)
    }
  }
  if (missing.length === 0) return
  await Promise.all(missing.map((scope) => loadSingleScope(instance, state, locale, scope)))
}

export async function loadLocaleMessages(locale: LocaleCode): Promise<void> {
  const instance = getAppRuntimeContext()?.i18n ?? standaloneI18n
  const state = getInstanceState(instance)
  const tasks: Promise<void>[] = [loadCoreLocale(instance, state, locale)]
  for (const scope of state.activeScopes) {
    tasks.push(loadSingleScope(instance, state, locale, scope))
  }
  await Promise.all(tasks)
}

registerLocaleScopeLoader((scopes) => loadLocaleScopes(scopes))
registerLocaleScopeLoadedChecker((scopes) => hasLoadedLocaleScopes(scopes))

export async function initI18n(): Promise<void> {
  const current = getLocale()
  await loadLocaleMessages(current)
  if (typeof document !== 'undefined') document.documentElement.setAttribute('lang', current)
}

let registeredRouter: Router | null = null

export function registerLocaleRouter(router: Router): void {
  registeredRouter = router
}

export async function setLocale(locale: string): Promise<void> {
  if (!isLocaleCode(locale)) {
    return
  }

  const instance = getAppRuntimeContext()?.i18n ?? standaloneI18n
  const state = getInstanceState(instance)
  const seq = ++state.localeSwitchSeq

  await loadLocaleMessages(locale)
  if (seq !== state.localeSwitchSeq) return

  i18n.global.locale.value = locale
  if (typeof document === 'undefined') return
  localStorage.setItem(LOCALE_KEY, locale)
  document.cookie = `app_locale=${locale}; Path=/; SameSite=Lax; Max-Age=31536000`
  document.documentElement.setAttribute('lang', locale)

  // 同步更新浏览器页签标题，使其跟随语言切换（由 router/index.ts 注入，避免 i18n -> router 环依赖）
  const runtime = getAppRuntimeContext()
  const router = runtime?.router ?? registeredRouter
  if (!router) return
  const { applyDocumentTitle } = await import('@/router/documentTitle')
  if (seq !== state.localeSwitchSeq) return
  applyDocumentTitle(router.currentRoute.value)
}

export function getLocale(): LocaleCode {
  const current = i18n.global.locale.value
  return isLocaleCode(current) ? current : DEFAULT_LOCALE
}

export const availableLocales = [
  { code: 'en', name: 'English', flag: '🇺🇸' },
  { code: 'zh', name: '中文', flag: '🇨🇳' }
] as const

export default i18n
