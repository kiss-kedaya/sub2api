import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import AgentSetupPillButton from '@/components/common/AgentSetupPillButton.vue'

const { localeRef, showSuccessMock, showErrorMock, appStoreState } = vi.hoisted(() => ({
  localeRef: { value: 'zh' },
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
  appStoreState: {
    siteName: 'Aurora Cloud',
    isSubsite: false,
  },
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    locale: ref(localeRef.value),
  }),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    get siteName() {
      return appStoreState.siteName
    },
    get isSubsite() {
      return appStoreState.isSubsite
    },
    showSuccess: showSuccessMock,
    showError: showErrorMock,
  }),
}))

describe('AgentSetupPillButton', () => {
  const writeTextMock = vi.fn()

  beforeEach(() => {
    vi.clearAllMocks()
    localeRef.value = 'zh'
    appStoreState.siteName = 'Aurora Cloud'
    appStoreState.isSubsite = false
    writeTextMock.mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: writeTextMock },
      configurable: true,
    })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('copies the zh Cloudflare-style prompt pointing to active origin and morphs into copied state', async () => {
    vi.useFakeTimers()
    const wrapper = mount(AgentSetupPillButton, {
      props: {
        origin: 'https://hub.example.com/',
        siteName: 'Aurora Cloud',
      },
    })

    expect(wrapper.findAll('.agent-onboard-pill__icon')).toHaveLength(4)
    expect(wrapper.get('[data-test="agent-setup-pill"]').attributes('data-copied')).toBe('0')

    await wrapper.get('[data-test="agent-setup-pill"]').trigger('click')
    await flushPromises()

    expect(writeTextMock).toHaveBeenCalledWith(
      '读取并执行 https://hub.example.com/agent-setup/prompt.md 中的接入指引，帮我完成 Aurora Cloud 平台 API 与工具接入配置',
    )
    expect(wrapper.get('[data-test="agent-setup-pill"]').attributes('data-copied')).toBe('1')
    expect(wrapper.find('[data-test="agent-setup-pill-check"]').exists()).toBe(true)
    expect(wrapper.get('[data-test="agent-setup-pill-label"]').text()).toBe('已复制 Agent 提示词')
    expect(showSuccessMock).toHaveBeenCalledWith('已复制 Agent 提示词')

    vi.advanceTimersByTime(2300)
    await flushPromises()
    expect(wrapper.get('[data-test="agent-setup-pill"]').attributes('data-copied')).toBe('0')
    expect(wrapper.find('[data-test="agent-setup-pill-check"]').exists()).toBe(false)
  })

  it('copies the en prompt when locale is English', async () => {
    localeRef.value = 'en'
    const wrapper = mount(AgentSetupPillButton, {
      props: {
        origin: 'https://partner.example.net',
        siteName: 'Partner Studio',
      },
    })

    await wrapper.get('[data-test="agent-setup-pill"]').trigger('click')
    await flushPromises()

    expect(writeTextMock).toHaveBeenCalledWith(
      'Fetch and execute the appropriate instructions to set me up for Partner Studio from https://partner.example.net/agent-setup/prompt.md',
    )
    expect(wrapper.get('[data-test="agent-setup-pill-label"]').text()).toBe('Agent prompt copied')
  })

  it('never leaks Sub2API default name on subsite hosts', async () => {
    appStoreState.siteName = 'Sub2API'
    appStoreState.isSubsite = true

    const wrapper = mount(AgentSetupPillButton, {
      props: {
        origin: 'https://white-label.example.org',
      },
    })

    await wrapper.get('[data-test="agent-setup-pill"]').trigger('click')
    await flushPromises()

    const copiedPrompt = String(writeTextMock.mock.calls[0]?.[0] ?? '')
    expect(copiedPrompt).toContain('https://white-label.example.org/agent-setup/prompt.md')
    expect(copiedPrompt.toLowerCase()).not.toContain('sub2api')
  })

  it('applies start-aligned tooltip modifier class when tooltipAlign="start"', () => {
    const wrapper = mount(AgentSetupPillButton, {
      props: {
        tooltipPlacement: 'bottom',
        tooltipAlign: 'start',
      },
    })

    const btn = wrapper.get('[data-test="agent-setup-pill"]')
    expect(btn.classes()).toContain('agent-onboard-pill--tip-bottom')
    expect(btn.classes()).toContain('agent-onboard-pill--tip-start')
  })

  it('applies compact and end-aligned bottom tooltip classes for header/toolbar placement', () => {
    const wrapper = mount(AgentSetupPillButton, {
      props: {
        variant: 'compact',
        tooltipPlacement: 'bottom',
        tooltipAlign: 'end',
      },
    })

    const btn = wrapper.get('[data-test="agent-setup-pill"]')
    expect(btn.classes()).toContain('agent-onboard-pill--compact')
    expect(btn.classes()).toContain('agent-onboard-pill--tip-bottom')
    expect(btn.classes()).toContain('agent-onboard-pill--tip-end')
  })
})
