import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { beforeEach, afterEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import AppUpdateBanner from '../AppUpdateBanner.vue'
import ReleaseChangelogModal from '../ReleaseChangelogModal.vue'
import { resetReleaseChangelogStateForTest, useReleaseChangelog } from '@/composables/useReleaseChangelog'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'

const updateAvailableRef = ref(false)
const latestVersionRef = ref('')
const blockingOpenRef = ref(false)
const reloadNowSpy = vi.fn()
const localeRef = ref('zh')

vi.mock('@/composables/useAppUpdate', () => ({
  useAppUpdate: () => ({
    updateAvailable: updateAvailableRef,
    latestVersion: latestVersionRef,
    blockingOpen: blockingOpenRef,
    start: vi.fn(),
    check: vi.fn(),
    ensureFresh: vi.fn(),
    reloadNow: reloadNowSpy,
  }),
}))

vi.mock('vue-i18n', () => ({
  createI18n: () => ({
    global: {
      t: (key: string) => key,
      locale: { value: 'zh' },
    },
  }),
  useI18n: () => ({
    t: (key: string) => key,
    locale: localeRef,
  }),
}))

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: {
    show: { type: Boolean, default: false },
    title: { type: String, default: '' },
    description: { type: String, default: '' },
    width: { type: String, default: 'normal' },
  },
  emits: ['close'],
  template: `
    <div v-if="show" data-testid="base-dialog-stub" :data-width="width">
      <div class="title">{{ title }}</div>
      <slot />
      <slot name="footer" />
    </div>
  `,
})

const UButtonStub = defineComponent({
  name: 'UButton',
  props: {
    label: { type: String, default: '' },
  },
  emits: ['click'],
  template: `<button type="button" v-bind="$attrs" @click="$emit('click')">{{ label }}<slot /></button>`,
})

const UBadgeStub = defineComponent({
  name: 'UBadge',
  template: `<span v-bind="$attrs"><slot /></span>`,
})

const UAlertStub = defineComponent({
  name: 'UAlert',
  props: { title: { type: String, default: '' } },
  template: `<div v-bind="$attrs">{{ title }}</div>`,
})

const USkeletonStub = defineComponent({
  name: 'USkeleton',
  template: `<div v-bind="$attrs" />`,
})

describe('AppUpdateBanner & ReleaseChangelogModal (#1072)', () => {
  let fetchMock: ReturnType<typeof vi.fn>

  beforeEach(() => {
    setActivePinia(createPinia())
    resetReleaseChangelogStateForTest()
    updateAvailableRef.value = false
    latestVersionRef.value = ''
    blockingOpenRef.value = false
    reloadNowSpy.mockReset()
    localeRef.value = 'zh'
    fetchMock = vi.fn()
    vi.stubGlobal('fetch', fetchMock)
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('opens release changelog from AppUpdateBanner with cache-busting fetch and renders main-site version + items', async () => {
    updateAvailableRef.value = true
    latestVersionRef.value = '2.5.6'
    fetchMock.mockResolvedValueOnce({
      ok: true,
      json: async () => ({
        code: 0,
        data: {
          version: '2.5.6',
          published_at: '2026-12-15',
          summary_zh: '本次更新优化了控制台体验',
          summary_en: 'Improved console experience',
          items: [
            {
              category: 'feature',
              title_zh: '内置更新日志',
              title_en: 'In-app changelog',
              detail_zh: '刷新前可查看变更',
              detail_en: 'Preview changes before reload',
            },
          ],
        },
      }),
    })

    const banner = mount(AppUpdateBanner)
    const modal = mount(ReleaseChangelogModal, {
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Button: UButtonStub,
          UButton: UButtonStub,
          Badge: UBadgeStub,
          UBadge: UBadgeStub,
          Alert: UAlertStub,
          UAlert: UAlertStub,
          Skeleton: USkeletonStub,
          USkeleton: USkeletonStub,
        },
      },
    })

    expect(banner.find('[data-testid="app-update-changelog"]').exists()).toBe(true)
    await banner.find('[data-testid="app-update-changelog"]').trigger('click')
    await flushPromises()

    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(String(fetchMock.mock.calls[0][0])).toContain('/settings/release-changelog?_=' )
    expect(modal.find('[data-testid="release-changelog-version"]').text()).toBe('v2.5.6')
    expect(modal.find('[data-testid="release-changelog-summary"]').text()).toContain('本次更新优化了控制台体验')
    expect(modal.findAll('[data-testid="release-changelog-item"]')).toHaveLength(1)
    expect(modal.find('[data-slot="dotInner"]').exists()).toBe(true)
    expect(modal.text()).toContain('内置更新日志')

    // Refresh CTA reloads immediately
    await modal.find('[data-testid="release-changelog-refresh"]').trigger('click')
    expect(reloadNowSpy).toHaveBeenCalledTimes(1)
  })

  it('strictly omits raw version pill on isolated subsite hosts while showing clean neutral items in English locale', async () => {
    localeRef.value = 'en'
    const appStore = useAppStore()
    appStore.cachedPublicSettings = {
      tenant_isolated: true,
    } as typeof appStore.cachedPublicSettings
    const authStore = useAuthStore()
    authStore.user = null

    fetchMock.mockResolvedValueOnce({
      ok: true,
      json: async () => ({
        code: 0,
        data: {
          version: '2.5.6',
          published_at: '2026-12-15',
          summary_zh: '中性中文摘要',
          summary_en: 'Neutral English summary',
          items: [
            {
              category: 'fix',
              title_zh: '修复显示异常',
              title_en: 'Fixed display issue',
            },
          ],
        },
      }),
    })

    const modal = mount(ReleaseChangelogModal, {
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Button: UButtonStub,
          UButton: UButtonStub,
          Badge: UBadgeStub,
          UBadge: UBadgeStub,
          Alert: UAlertStub,
          UAlert: UAlertStub,
          Skeleton: USkeletonStub,
          USkeleton: USkeletonStub,
        },
      },
    })

    const { openChangelog } = useReleaseChangelog()
    await openChangelog()
    await flushPromises()

    expect(modal.find('[data-testid="release-changelog-version"]').exists()).toBe(false)
    expect(modal.find('[data-testid="release-changelog-summary"]').text()).toBe('Neutral English summary')
    expect(modal.text()).toContain('Fixed display issue')
    expect(modal.find('[data-testid="release-changelog-refresh"]').exists()).toBe(false)
    expect(modal.findAll('a')).toHaveLength(0)
  })

  it('attaches Bearer auth_token on logged-in requests and falls back to /settings/public?changelog=1 on edge 401', async () => {
    localStorage.setItem('auth_token', 'jwt-demo-tok')
    try {
      fetchMock
        .mockResolvedValueOnce({
          ok: false,
          status: 401,
          json: async () => ({ code: 401, message: 'Unauthorized' }),
        })
        .mockResolvedValueOnce({
          ok: true,
          json: async () => ({
            code: 0,
            data: {
              version: '2.5.6',
              published_at: '2026-12-15',
              summary_zh: '兜底通道加载成功',
              summary_en: 'Loaded via fallback',
              items: [
                {
                  category: 'improvement',
                  title_zh: '侧边栏充值入口合并',
                  title_en: 'Unified recharge navigation',
                },
              ],
            },
          }),
        })

      const modal = mount(ReleaseChangelogModal, {
        global: {
          stubs: {
            BaseDialog: BaseDialogStub,
            Button: UButtonStub,
            UButton: UButtonStub,
            Badge: UBadgeStub,
            UBadge: UBadgeStub,
            Alert: UAlertStub,
            UAlert: UAlertStub,
            Skeleton: USkeletonStub,
            USkeleton: USkeletonStub,
          },
        },
      })

      const { openChangelog } = useReleaseChangelog()
      await openChangelog()
      await flushPromises()

      expect(fetchMock).toHaveBeenCalledTimes(2)
      expect(String(fetchMock.mock.calls[0][0])).toContain('/settings/release-changelog')
      expect((fetchMock.mock.calls[0][1] as RequestInit)?.headers).toMatchObject({
        Accept: 'application/json',
        Authorization: 'Bearer jwt-demo-tok',
      })
      expect(String(fetchMock.mock.calls[1][0])).toContain('/settings/public?changelog=1')
      expect(modal.find('[data-testid="release-changelog-error"]').exists()).toBe(false)
      expect(modal.find('[data-testid="release-changelog-summary"]').text()).toBe('兜底通道加载成功')
      expect(modal.text()).toContain('侧边栏充值入口合并')
      modal.unmount()
    } finally {
      localStorage.removeItem('auth_token')
    }
  })

  it('shows retryable error state when both primary and fallback endpoints fail', async () => {
    fetchMock
      .mockResolvedValueOnce({ ok: false, status: 401 })
      .mockResolvedValueOnce({ ok: false, status: 503 })
      .mockResolvedValueOnce({
        ok: true,
        json: async () => ({
          code: 0,
          data: {
            version: '2.5.6',
            published_at: '2026-12-15',
            summary_zh: '重试后加载成功',
            items: [{ category: 'fix', title_zh: '恢复展示' }],
          },
        }),
      })

    const modal = mount(ReleaseChangelogModal, {
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Button: UButtonStub,
          UButton: UButtonStub,
          Badge: UBadgeStub,
          UBadge: UBadgeStub,
          Alert: UAlertStub,
          UAlert: UAlertStub,
          Skeleton: USkeletonStub,
          USkeleton: USkeletonStub,
        },
      },
    })

    const { openChangelog } = useReleaseChangelog()
    await openChangelog()
    await flushPromises()

    expect(modal.find('[data-testid="release-changelog-error"]').exists()).toBe(true)
    await modal.find('[data-testid="release-changelog-retry"]').trigger('click')
    await flushPromises()

    expect(modal.find('[data-testid="release-changelog-error"]').exists()).toBe(false)
    expect(modal.find('[data-testid="release-changelog-summary"]').text()).toBe('重试后加载成功')
    modal.unmount()
  })

  it('renders expandable historical releases timeline with latest badge and expand/collapse toggle (#1202)', async () => {
    fetchMock.mockResolvedValueOnce({
      ok: true,
      json: async () => ({
        code: 0,
        data: {
          version: '2.5.10',
          published_at: '2026-12-16',
          summary_zh: '最新版本摘要',
          items: [
            {
              category: 'feature',
              title_zh: '新增历史更新日志列表',
              detail_zh: '可展开查看历次版本变更',
            },
          ],
          releases: [
            {
              version: '2.5.10',
              published_at: '2026-12-16',
              summary_zh: '最新版本摘要',
              items: [
                {
                  category: 'feature',
                  title_zh: '新增历史更新日志列表',
                  detail_zh: '可展开查看历次版本变更',
                },
              ],
            },
            {
              version: '2.5.9',
              published_at: '2026-12-15',
              summary_zh: '历史版本摘要 2.5.9',
              items: [
                {
                  category: 'fix',
                  title_zh: '历史修复项 2.5.9',
                },
              ],
            },
            {
              version: '2.5.8',
              published_at: '2026-12-14',
              body: '纯文本历史说明 2.5.8',
              items: [],
            },
          ],
        },
      }),
    })

    const modal = mount(ReleaseChangelogModal, {
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Button: UButtonStub,
          UButton: UButtonStub,
          Badge: UBadgeStub,
          UBadge: UBadgeStub,
          Alert: UAlertStub,
          UAlert: UAlertStub,
          Skeleton: USkeletonStub,
          USkeleton: USkeletonStub,
        },
      },
    })

    const { openChangelog } = useReleaseChangelog()
    await openChangelog()
    await flushPromises()

    expect(modal.find('[data-testid="release-changelog-history-count"]').exists()).toBe(true)
    expect(modal.findAll('[data-testid="release-changelog-entry"]')).toHaveLength(3)
    expect(modal.find('[data-testid="release-changelog-latest-badge"]').exists()).toBe(true)
    expect(modal.find('[data-testid="release-changelog-version"]').text()).toBe('v2.5.10')

    // Latest release expanded by default; older releases collapsed until clicked.
    expect(modal.text()).toContain('新增历史更新日志列表')
    expect(modal.text()).not.toContain('历史修复项 2.5.9')

    const toggles = modal.findAll('[data-testid="release-changelog-entry-toggle"]')
    expect(toggles).toHaveLength(3)
    await toggles[1].trigger('click')
    await flushPromises()
    expect(modal.text()).toContain('历史修复项 2.5.9')

    // Expand all reveals the plain-body third release too; clicking again collapses older ones.
    await modal.find('[data-testid="release-changelog-toggle-all"]').trigger('click')
    await flushPromises()
    expect(modal.find('[data-testid="release-changelog-entry-body"]').text()).toContain('纯文本历史说明 2.5.8')

    await modal.find('[data-testid="release-changelog-toggle-all"]').trigger('click')
    await flushPromises()
    expect(modal.find('[data-testid="release-changelog-entry-body"]').exists()).toBe(false)
    expect(modal.text()).toContain('新增历史更新日志列表')

    modal.unmount()
  })

  it('omits version badges across all historical releases on isolated subsite hosts (#1202)', async () => {
    const appStore = useAppStore()
    appStore.cachedPublicSettings = {
      tenant_isolated: true,
    } as typeof appStore.cachedPublicSettings
    const authStore = useAuthStore()
    authStore.user = null

    fetchMock.mockResolvedValueOnce({
      ok: true,
      json: async () => ({
        code: 0,
        data: {
          version: '2.5.10',
          published_at: '2026-12-16',
          items: [{ category: 'improvement', title_zh: '中性优化 A' }],
          releases: [
            {
              version: '2.5.10',
              published_at: '2026-12-16',
              items: [{ category: 'improvement', title_zh: '中性优化 A' }],
            },
            {
              version: '2.5.9',
              published_at: '2026-12-15',
              items: [{ category: 'fix', title_zh: '中性修复 B' }],
            },
          ],
        },
      }),
    })

    const modal = mount(ReleaseChangelogModal, {
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Button: UButtonStub,
          UButton: UButtonStub,
          Badge: UBadgeStub,
          UBadge: UBadgeStub,
          Alert: UAlertStub,
          UAlert: UAlertStub,
          Skeleton: USkeletonStub,
          USkeleton: USkeletonStub,
        },
      },
    })

    const { openChangelog } = useReleaseChangelog()
    await openChangelog()
    await flushPromises()

    expect(modal.find('[data-testid="release-changelog-version"]').exists()).toBe(false)
    expect(modal.find('[data-testid="release-changelog-entry-version"]').exists()).toBe(false)
    expect(modal.text()).not.toContain('2.5.10')
    expect(modal.text()).not.toContain('2.5.9')
    expect(modal.findAll('a')).toHaveLength(0)
    modal.unmount()
  })

  it('keeps fixed wide modal width and surfaces refresh errors calmly while preserving loaded changelog', async () => {
    fetchMock
      .mockResolvedValueOnce({
        ok: true,
        json: async () => ({
          code: 0,
          data: {
            version: '2.5.10',
            published_at: '2026-12-16',
            summary_zh: '已加载版本摘要',
            items: [{ category: 'feature', title_zh: '稳定功能项' }],
            releases: [
              {
                version: '2.5.10',
                published_at: '2026-12-16',
                summary_zh: '已加载版本摘要',
                items: [{ category: 'feature', title_zh: '稳定功能项' }],
              },
              {
                version: '2.5.9',
                published_at: '2026-12-15',
                items: [{ category: 'fix', title_zh: '历史修复' }],
              },
            ],
          },
        }),
      })
      .mockResolvedValueOnce({ ok: false, status: 503 })

    const modal = mount(ReleaseChangelogModal, {
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Button: UButtonStub,
          UButton: UButtonStub,
          Badge: UBadgeStub,
          UBadge: UBadgeStub,
          Alert: UAlertStub,
          UAlert: UAlertStub,
          Skeleton: USkeletonStub,
          USkeleton: USkeletonStub,
        },
      },
    })

    const { openChangelog } = useReleaseChangelog()
    await openChangelog()
    await flushPromises()

    expect(modal.get('[data-testid="base-dialog-stub"]').attributes('data-width')).toBe('wide')
    expect(modal.find('[data-testid="release-changelog-refresh-error"]').exists()).toBe(false)

    await modal.get('[data-testid="release-changelog-reload"]').trigger('click')
    await flushPromises()

    expect(modal.find('[data-testid="release-changelog-refresh-error"]').exists()).toBe(true)
    expect(modal.text()).toContain('稳定功能项')
    modal.unmount()
  })

  it('overrides UChangelogVersions responsive desktop spacing and rail offsets cleanly', () => {
    const source = readFileSync(resolve(__dirname, '../ReleaseChangelogModal.vue'), 'utf8')
    expect(source).toContain("container: 'flex flex-col gap-y-4 sm:gap-y-4 lg:gap-y-4'")
    expect(source).toContain('start-auto ms-0 h-auto')
    expect(source).toContain('left-0 start-0 top-2.5 flex lg:flex')
  })
})
