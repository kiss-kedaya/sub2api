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
  },
  emits: ['close'],
  template: `
    <div v-if="show" data-testid="base-dialog-stub">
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
})
