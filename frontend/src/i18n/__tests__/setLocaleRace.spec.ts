import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

function deferred<T = void>() {
  let resolve!: (value: T | PromiseLike<T>) => void
  const promise = new Promise<T>((res) => {
    resolve = res
  })
  return { promise, resolve }
}

const gates = vi.hoisted(() => ({
  zhCore: null as null | { promise: Promise<void>; resolve: () => void },
  enCore: null as null | { promise: Promise<void>; resolve: () => void },
  applyDocumentTitle: vi.fn(),
}))

vi.mock('@runtime/context', () => ({ getAppRuntimeContext: () => undefined }))

vi.mock('@/i18n/locales/zh/core', async () => {
  if (gates.zhCore) await gates.zhCore.promise
  return { default: { common: { hello: '你好' } } }
})

vi.mock('@/i18n/locales/en/core', async () => {
  if (gates.enCore) await gates.enCore.promise
  return { default: { common: { hello: 'Hello' } } }
})

vi.mock('@/router/documentTitle', () => ({
  applyDocumentTitle: gates.applyDocumentTitle,
}))

describe('setLocale race guard (FECORE-08)', () => {
  beforeEach(() => {
    localStorage.clear()
    document.cookie = 'app_locale=; Path=/; Max-Age=0'
    document.documentElement.setAttribute('lang', 'en')
    gates.zhCore = null
    gates.enCore = null
    gates.applyDocumentTitle.mockReset()
    vi.resetModules()
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('ignores a slower earlier setLocale resolving after a newer switch (loadLocaleMessages boundary)', async () => {
    gates.zhCore = deferred()
    gates.enCore = deferred()
    const mod = await import('@/i18n')
    mod.registerLocaleRouter({ currentRoute: { value: { name: 'Home' } } } as never)

    const first = mod.setLocale('zh')
    const second = mod.setLocale('en')

    gates.enCore.resolve()
    await second
    expect(mod.i18n.global.locale.value).toBe('en')
    expect(localStorage.getItem('app_locale')).toBe('en')
    expect(document.documentElement.getAttribute('lang')).toBe('en')
    expect(document.cookie).toContain('app_locale=en')
    expect(gates.applyDocumentTitle).toHaveBeenCalledTimes(1)

    // Resolving the older 'zh' switch afterwards must NOT overwrite state
    gates.zhCore.resolve()
    await first
    expect(mod.i18n.global.locale.value).toBe('en')
    expect(localStorage.getItem('app_locale')).toBe('en')
    expect(document.documentElement.getAttribute('lang')).toBe('en')
    expect(document.cookie).toContain('app_locale=en')
    expect(gates.applyDocumentTitle).toHaveBeenCalledTimes(1)
  })

  it('skips stale applyDocumentTitle when superseded before dynamic documentTitle import resolves', async () => {
    const mod = await import('@/i18n')
    mod.registerLocaleRouter({ currentRoute: { value: { name: 'Dashboard' } } } as never)

    const originalSetAttr = document.documentElement.setAttribute.bind(document.documentElement)
    let second: Promise<void> | null = null
    vi.spyOn(document.documentElement, 'setAttribute').mockImplementation((name, value) => {
      originalSetAttr(name, value)
      if (name === 'lang' && value === 'zh' && !second) {
        // Trigger a newer switch right before the first call awaits import('@/router/documentTitle')
        second = mod.setLocale('en')
      }
    })

    const first = mod.setLocale('zh')
    await first
    expect(second).not.toBeNull()
    await second

    // Only the latest switch ('en') may invoke applyDocumentTitle
    expect(gates.applyDocumentTitle).toHaveBeenCalledTimes(1)
    expect(mod.i18n.global.locale.value).toBe('en')
    expect(document.documentElement.getAttribute('lang')).toBe('en')
  })
})
