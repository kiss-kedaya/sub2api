import { describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick, ref } from 'vue'
import { mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import UDropdownMenu from '@nuxt/ui/components/DropdownMenu.vue'
import AccountAutoRefreshButton from '../AccountAutoRefreshButton.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key}:${JSON.stringify(params)}` : key
    })
  }
})

function makeRouter() {
  return createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }]
  })
}

describe('AccountAutoRefreshButton', () => {
  it('isolates 1s countdown reactivity from parent render effects', async () => {
    const countdown = ref(30)
    let parentRenderCount = 0

    const Host = defineComponent({
      setup() {
        const enabled = ref(true)
        const open = ref(false)
        const intervalSeconds = ref(30)
        const intervals = [5, 10, 15, 30] as const
        const getCountdown = () => countdown.value

        return () => {
          parentRenderCount += 1
          return h(AccountAutoRefreshButton, {
            enabled: enabled.value,
            intervalSeconds: intervalSeconds.value,
            intervals,
            open: open.value,
            getCountdown,
            'onUpdate:open': (v: boolean) => { open.value = v },
            'onUpdate:enabled': (v: boolean) => { enabled.value = v },
            'onUpdate:interval': (v: number) => { intervalSeconds.value = v }
          })
        }
      }
    })

    const wrapper = mount(Host, {
      global: {
        plugins: [makeRouter()]
      }
    })

    expect(parentRenderCount).toBe(1)
    expect(wrapper.get('[data-test="account-auto-refresh-countdown"]').text()).toBe(
      'admin.accounts.autoRefreshCountdown:{"seconds":30}'
    )

    // Tick the countdown 5 times: child updates every tick, parent renders 0 additional times.
    for (const nextSeconds of [29, 28, 27, 26, 25]) {
      countdown.value = nextSeconds
      await nextTick()
      expect(wrapper.get('[data-test="account-auto-refresh-countdown"]').text()).toBe(
        `admin.accounts.autoRefreshCountdown:{"seconds":${nextSeconds}}`
      )
    }
    expect(parentRenderCount).toBe(1)
    wrapper.unmount()
  })

  it('emits toggle and interval changes from dropdown items', async () => {
    const countdown = ref(15)
    const wrapper = mount(AccountAutoRefreshButton, {
      props: {
        enabled: false,
        intervalSeconds: 30,
        intervals: [5, 10, 15, 30],
        open: false,
        getCountdown: () => countdown.value
      },
      global: {
        plugins: [makeRouter()]
      }
    })

    expect(wrapper.find('[data-test="account-auto-refresh-countdown"]').exists()).toBe(false)
    const menu = wrapper.getComponent(UDropdownMenu)
    const items = (menu.props('items') as Array<Array<{
      label: string
      checked?: boolean
      onUpdateChecked?: (v: boolean) => void
    }>>).flat()

    const toggleItem = items.find((item) => item.label === 'admin.accounts.enableAutoRefresh')
    expect(toggleItem?.checked).toBe(false)
    toggleItem?.onUpdateChecked?.(true)
    expect(wrapper.emitted('update:enabled')).toEqual([[true]])

    const interval10Item = items.find((item) => item.label === 'admin.accounts.refreshInterval10s')
    expect(interval10Item?.checked).toBe(false)
    interval10Item?.onUpdateChecked?.(true)
    expect(wrapper.emitted('update:interval')).toEqual([[10]])

    const interval30Item = items.find((item) => item.label === 'admin.accounts.refreshInterval30s')
    expect(interval30Item?.checked).toBe(true)

    menu.vm.$emit('update:open', true)
    expect(wrapper.emitted('update:open')).toEqual([[true]])
    wrapper.unmount()
  })
})
