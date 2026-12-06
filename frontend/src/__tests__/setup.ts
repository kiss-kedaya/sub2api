/**
 * Vitest 测试环境设置
 * 提供全局 mock 和测试工具
 */
import { config } from '@vue/test-utils'
import { afterEach, beforeEach, vi } from 'vitest'
import { _api as iconifyApi } from '@iconify/vue'
import { defineComponent, h, type ConcreteComponent } from 'vue'
import { clearViewCache, setViewCacheScope } from '@/utils/viewCache'
import { resetRouteDataPrefetchCooldowns } from '@/router/routePrefetchRegistry'

// Keep per-test SWR cache and prefetch throttle state isolated across suites.
beforeEach(() => {
  if (typeof setViewCacheScope === 'function') setViewCacheScope('')
  if (typeof clearViewCache === 'function') clearViewCache()
  if (typeof resetRouteDataPrefetchCooldowns === 'function') resetRouteDataPrefetchCooldowns()
})

afterEach(() => {
  if (typeof setViewCacheScope === 'function') setViewCacheScope('')
  if (typeof clearViewCache === 'function') clearViewCache()
  if (typeof resetRouteDataPrefetchCooldowns === 'function') resetRouteDataPrefetchCooldowns()
})

// Nuxt UI icons (UIcon) load through @iconify/vue. Specs do not install the bundled icon set,
// so a missing icon would be fetched from api.iconify.design. Keep specs offline, as the app
// does (src/plugins/nuxtUi.ts): an unbundled icon renders empty instead.
iconifyApi.setFetch((async () => {
  throw new Error('Iconify API disabled in tests')
}) as typeof fetch)

// Portal wrapper components named "Teleport" (reka-ui's, used by every Nuxt UI overlay, and
// BaseDialog's) are matched by a spec's `stubs: { teleport: true }`, and the default stub would drop
// their content. Render them in place instead, through one stable component: Vue Test Utils rebuilds
// its own teleport stub on every render, which would remount (and can loop) an overlay that
// re-renders, such as a menu while the user types or a dialog whose props change.
const isTeleportWrapper = (component: ConcreteComponent) => {
  const name = (component as { __name?: string; name?: string }).__name ?? component.name
  return name === 'Teleport' && !(component as { __isTeleport?: boolean }).__isTeleport
}
const InlineOverlayPortal = defineComponent({
  name: 'InlineOverlayPortal',
  props: { to: null, disabled: Boolean, defer: Boolean, forceMount: Boolean },
  setup(_props, { slots }) {
    return () => h('teleport-stub', null, slots.default?.())
  }
})
config.plugins.createStubs = (({ component }) =>
  isTeleportWrapper(component) ? InlineOverlayPortal : undefined) as unknown as typeof config.plugins.createStubs

function createMemoryStorage(): Storage {
  const values = new Map<string, string>()

  return {
    get length() {
      return values.size
    },
    clear() {
      values.clear()
    },
    getItem(key: string) {
      return values.has(key) ? values.get(key)! : null
    },
    key(index: number) {
      return Array.from(values.keys())[index] ?? null
    },
    removeItem(key: string) {
      values.delete(key)
    },
    setItem(key: string, value: string) {
      values.set(key, String(value))
    }
  }
}

if (typeof globalThis.localStorage === 'undefined' || typeof globalThis.localStorage.getItem !== 'function') {
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    value: createMemoryStorage()
  })
}

if (typeof window !== 'undefined' && typeof window.localStorage.getItem !== 'function') {
  Object.defineProperty(window, 'localStorage', {
    configurable: true,
    value: globalThis.localStorage
  })
}

// Mock requestIdleCallback (Safari < 15 不支持)
if (typeof globalThis.requestIdleCallback === 'undefined') {
  globalThis.requestIdleCallback = ((callback: IdleRequestCallback) => {
    return window.setTimeout(() => callback({ didTimeout: false, timeRemaining: () => 50 }), 1)
  }) as unknown as typeof requestIdleCallback
}

if (typeof globalThis.cancelIdleCallback === 'undefined') {
  globalThis.cancelIdleCallback = ((id: number) => {
    window.clearTimeout(id)
  }) as unknown as typeof cancelIdleCallback
}

// Mock matchMedia (jsdom 未实现;DataTable 等组件依赖它做桌面/移动分支)
if (typeof window !== 'undefined' && typeof window.matchMedia !== 'function') {
  window.matchMedia = ((query: string) => ({
    matches: true, // 测试默认按桌面视口渲染表格
    media: query,
    onchange: null,
    addListener: vi.fn(),
    removeListener: vi.fn(),
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    dispatchEvent: vi.fn(),
  })) as unknown as typeof window.matchMedia
}

// Mock Element.scrollIntoView (jsdom 未实现;TimeWheelPicker 等组件打开时滚动到选中项)
// configurable,单个 spec 仍可用 Object.defineProperty 换成自己的 vi.fn() 做断言
if (typeof Element !== 'undefined' && typeof Element.prototype.scrollIntoView !== 'function') {
  Object.defineProperty(Element.prototype, 'scrollIntoView', {
    configurable: true,
    writable: true,
    value: vi.fn(),
  })
}

// Mock IntersectionObserver
class MockIntersectionObserver {
  observe = vi.fn()
  disconnect = vi.fn()
  unobserve = vi.fn()
}

globalThis.IntersectionObserver = MockIntersectionObserver as unknown as typeof IntersectionObserver

// Mock ResizeObserver
class MockResizeObserver {
  observe = vi.fn()
  disconnect = vi.fn()
  unobserve = vi.fn()
}

globalThis.ResizeObserver = MockResizeObserver as unknown as typeof ResizeObserver

// Vue Test Utils 全局配置
config.global.stubs = {
  // 可以在这里添加全局 stub
}

// 设置全局测试超时
vi.setConfig({ testTimeout: 10000 })
