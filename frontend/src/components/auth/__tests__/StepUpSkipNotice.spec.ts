import { readFileSync } from 'node:fs'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import StepUpSkipNotice from '../StepUpSkipNotice.vue'
import { recordStepUpSkip, resetStepUpSkipForTests } from '@/composables/useStepUpSkip'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: { time?: string }) => (params?.time ? `${key} ${params.time}` : key),
  }),
}))

enableAutoUnmount(afterEach)

function mountNotice() {
  return mount(StepUpSkipNotice, {
    global: { stubs: { UIcon: true } },
  })
}

describe('StepUpSkipNotice', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    resetStepUpSkipForTests()
  })

  afterEach(() => {
    resetStepUpSkipForTests()
    vi.useRealTimers()
  })

  it('is hidden when no sensitive request skipped 2FA', () => {
    const wrapper = mountNotice()
    expect(wrapper.find('[data-testid="step-up-skip-notice"]').exists()).toBe(false)
  })

  it('renders the localized copy with the remaining grace time', async () => {
    const wrapper = mountNotice()
    recordStepUpSkip(272)
    await flushPromises()

    const notice = wrapper.find('[data-testid="step-up-skip-notice"]')
    expect(notice.exists()).toBe(true)
    expect(notice.attributes('role')).toBe('status')
    expect(wrapper.find('[data-testid="step-up-skip-notice-text"]').text()).toContain(
      'stepUp.skipNotice 4:32',
    )
  })

  it('updates the countdown every second', async () => {
    const wrapper = mountNotice()
    recordStepUpSkip(272)
    await flushPromises()

    vi.advanceTimersByTime(1000)
    await flushPromises()

    expect(wrapper.find('[data-testid="step-up-skip-notice-text"]').text()).toContain('4:31')
  })

  it('uses the m:ss format for sub-minute windows', async () => {
    const wrapper = mountNotice()
    recordStepUpSkip(9)
    await flushPromises()
    expect(wrapper.find('[data-testid="step-up-skip-notice-text"]').text()).toContain('0:09')
  })

  it('uses GPU-only ease-out motion, reduced-motion guard, and safe-area bottom inset', async () => {
    const wrapper = mountNotice()
    recordStepUpSkip(30)
    await flushPromises()

    const notice = wrapper.get('[data-testid="step-up-skip-notice"]')
    expect(notice.classes()).toContain('bottom-[calc(1rem+env(safe-area-inset-bottom,0px))]')
    expect(notice.classes()).toContain('z-[60]')

    const sfc = readFileSync('src/components/auth/StepUpSkipNotice.vue', 'utf8')
    expect(sfc).toContain('enter-active-class="transition-[transform,opacity] duration-200 ease-out"')
    expect(sfc).toContain('leave-active-class="transition-[transform,opacity] duration-150 ease-out"')
    expect(sfc).not.toContain('ease-in')
    expect(sfc).not.toContain('transition-all')
    expect(sfc).toContain('backdrop-blur-md')
    expect(sfc).toContain('motion-reduce:translate-y-0')
  })

  it('collapses to a compact icon pill on 1-click toggle and re-expands cleanly, resetting after expiry', async () => {
    const wrapper = mountNotice()
    recordStepUpSkip(120)
    await flushPromises()

    const collapseBtn = wrapper.get('[data-testid="step-up-skip-notice-toggle"]')
    expect(collapseBtn.attributes('aria-expanded')).toBe('true')

    await collapseBtn.trigger('click')
    await flushPromises()

    const expandBtn = wrapper.get('[data-testid="step-up-skip-notice-toggle"]')
    expect(expandBtn.attributes('aria-expanded')).toBe('false')
    expect(wrapper.get('[data-testid="step-up-skip-notice-text"]').text()).toContain('2:00')

    await expandBtn.trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="step-up-skip-notice-toggle"]').attributes('aria-expanded')).toBe('true')

    // Collapse again, let grace window expire, and verify a new grace window starts expanded.
    await wrapper.get('[data-testid="step-up-skip-notice-toggle"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="step-up-skip-notice-toggle"]').attributes('aria-expanded')).toBe('false')

    vi.advanceTimersByTime(121_000)
    await flushPromises()
    expect(wrapper.find('[data-testid="step-up-skip-notice"]').exists()).toBe(false)

    recordStepUpSkip(90)
    await flushPromises()
    expect(wrapper.get('[data-testid="step-up-skip-notice-toggle"]').attributes('aria-expanded')).toBe('true')
  })

  it('keeps keyboard focus on the replacement toggle when collapsing and expanding', async () => {
    const wrapper = mountNotice()
    document.body.appendChild(wrapper.element)
    recordStepUpSkip(120)
    await flushPromises()

    const collapseBtn = wrapper.get('[data-testid="step-up-skip-notice-toggle"]')
    ;(collapseBtn.element as HTMLElement).focus()
    expect(document.activeElement).toBe(collapseBtn.element)

    await collapseBtn.trigger('click')
    await flushPromises()
    const expandBtn = wrapper.get('[data-testid="step-up-skip-notice-toggle"]')
    expect(expandBtn.attributes('aria-expanded')).toBe('false')
    expect(document.activeElement).toBe(expandBtn.element)

    await expandBtn.trigger('click')
    await flushPromises()
    const collapseAgain = wrapper.get('[data-testid="step-up-skip-notice-toggle"]')
    expect(collapseAgain.attributes('aria-expanded')).toBe('true')
    expect(document.activeElement).toBe(collapseAgain.element)
  })
})
