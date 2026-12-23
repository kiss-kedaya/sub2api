import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import EmptyState from '../EmptyState.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => key,
    te: (key: string) => key === 'keys.clearFilters',
  }),
}))

describe('EmptyState', () => {
  it('renders message prop when title is omitted instead of falling back to noData', () => {
    const wrapper = mount(EmptyState, {
      props: { message: 'No matching usage records' },
    })

    expect(wrapper.text()).toContain('No matching usage records')
    expect(wrapper.text()).not.toContain('common.noData')
    wrapper.unmount()
  })

  it('prefers title over message and falls back to common.noData when both are absent', () => {
    const withBoth = mount(EmptyState, {
      props: { title: 'Custom Title', message: 'Fallback Message' },
    })
    expect(withBoth.text()).toContain('Custom Title')
    withBoth.unmount()

    const bare = mount(EmptyState)
    expect(bare.text()).toContain('common.noData')
    bare.unmount()
  })

  it('renders a clear-filters action button and emits reset in search variant', async () => {
    const wrapper = mount(EmptyState, {
      props: { variant: 'search', message: 'No matches' },
    })

    const resetBtn = wrapper.get('[data-test="empty-state-reset"]')
    expect(resetBtn.text()).toContain('keys.clearFilters')
    await resetBtn.trigger('click')
    expect(wrapper.emitted('reset')).toHaveLength(1)
    wrapper.unmount()
  })
})
