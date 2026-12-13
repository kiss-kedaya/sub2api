import { defineComponent, h, nextTick } from 'vue'
import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'

import Select from '@/components/common/Select.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import { provideDashboardFrame } from '@/components/layout/dashboardFrame'
import AccountTableFilters from '../AccountTableFilters.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => key
  })
}))

const filters = () => ({
  search: 'retained search',
  platform: 'openai',
  type: 'oauth',
  status: 'active',
  privacy_mode: 'training_off',
  group: '12',
  page: 4,
  external_scope: 'retained'
})

// Nuxt UI buttons render for real (the toggle and the tags are UButtons); the shared
// SearchInput / Select wrappers are stubbed so their own internals stay out of this spec.
const stubs = { SearchInput: true, Select: true }

const mountFilters = () => mount(AccountTableFilters, {
  props: {
    searchQuery: 'retained search',
    filters: filters(),
    groups: [{ id: 12, name: 'Core pool' } as any]
  },
  global: { stubs }
})

describe('AccountTableFilters', () => {
  it('leaves search reload to the parent model listener instead of refreshing twice', async () => {
    const wrapper = mountFilters()
    wrapper.getComponent(SearchInput).vm.$emit('update:modelValue', 'grok')
    wrapper.getComponent(SearchInput).vm.$emit('search', 'grok')
    await nextTick()
    expect(wrapper.emitted('update:searchQuery')).toEqual([['grok']])
    expect(wrapper.emitted('change')).toBeUndefined()
    expect(wrapper.emitted('search')).toBeUndefined()
    wrapper.unmount()
  })

  it('forwards explicit SearchInput submit as search without emitting change', async () => {
    const wrapper = mountFilters()
    wrapper.getComponent(SearchInput).vm.$emit('submit', '#42001')
    await nextTick()
    expect(wrapper.emitted('search')).toEqual([['#42001']])
    expect(wrapper.emitted('change')).toBeUndefined()
    wrapper.unmount()
  })

  it('keeps focus on a remaining tag or the filter toggle after removing conditions', async () => {
    const wrapper = mount(AccountTableFilters, { attachTo: document.body, global: { stubs }, props: {
      searchQuery: '', filters: filters(),
      'onUpdate:filters': value => wrapper.setProps({ filters: value }),
    } })
    await wrapper.get('[data-filter-key="platform"]').trigger('click')
    await nextTick()
    expect(document.activeElement).toBe(wrapper.get('[data-filter-key="type"]').element)
    await wrapper.get('[data-test="reset-account-filters"]').trigger('click')
    await nextTick()
    expect(wrapper.findAll('.account-filter-tag')).toHaveLength(0)
    expect(document.activeElement).toBe(wrapper.get('.account-filter-toggle').element)
    wrapper.unmount()
  })

  it('collapses advanced filters on every viewport and exposes its state accessibly', async () => {
    const wrapper = mountFilters()
    const toggle = wrapper.get('.account-filter-toggle')

    expect(toggle.attributes('aria-expanded')).toBe('false')
    expect(toggle.attributes('aria-controls')).toBe('account-advanced-filters')
    expect(wrapper.get('#account-advanced-filters').attributes('style')).toContain('display: none')

    await toggle.trigger('click')

    expect(toggle.attributes('aria-expanded')).toBe('true')
    expect(wrapper.get('#account-advanced-filters').attributes('style')).toBe('')
  })

  it('emits exactly one change when a Select updates a filter', async () => {
    const wrapper = mountFilters()
    const platformSelect = wrapper.findAllComponents(Select)[0]

    platformSelect.vm.$emit('update:modelValue', 'gemini')
    platformSelect.vm.$emit('change', 'gemini', { value: 'gemini', label: 'Gemini' })
    await nextTick()

    expect(wrapper.emitted('update:filters')).toHaveLength(1)
    expect(wrapper.emitted('update:filters')?.[0]?.[0]).toMatchObject({
      search: 'retained search',
      platform: 'gemini',
      page: 4,
      external_scope: 'retained'
    })
    expect(wrapper.emitted('change')).toHaveLength(1)
  })

  it('shows active conditions and refreshes once when one is cleared', async () => {
    const wrapper = mountFilters()

    expect(wrapper.findAll('.account-filter-tag')).toHaveLength(5)
    await wrapper.get('[data-filter-key="platform"]').trigger('click')

    expect(wrapper.emitted('update:filters')).toHaveLength(1)
    expect(wrapper.emitted('update:filters')?.[0]?.[0]).toMatchObject({
      search: 'retained search',
      platform: '',
      type: 'oauth',
      page: 4,
      external_scope: 'retained'
    })
    expect(wrapper.emitted('change')).toHaveLength(1)
  })

  it('resets only the five managed filters and preserves search and external params', async () => {
    const wrapper = mountFilters()

    await wrapper.get('[data-test="reset-account-filters"]').trigger('click')

    expect(wrapper.emitted('update:filters')).toHaveLength(1)
    expect(wrapper.emitted('update:filters')?.[0]?.[0]).toEqual({
      search: 'retained search',
      platform: '',
      type: '',
      status: '',
      privacy_mode: '',
      group: '',
      page: 4,
      external_scope: 'retained'
    })
    expect(wrapper.emitted('change')).toHaveLength(1)
  })

  it('renders and resets upstream_host when present in filters', async () => {
    const wrapper = mount(AccountTableFilters, {
      props: {
        searchQuery: 'retained search',
        filters: {
          ...filters(),
          upstream_host: 'relay-a.example.com'
        },
        groups: [{ id: 12, name: 'Core pool' } as any]
      },
      global: { stubs }
    })

    expect(wrapper.find('[data-filter-key="upstream_host"]').exists()).toBe(true)
    await wrapper.get('[data-filter-key="upstream_host"]').trigger('click')
    expect(wrapper.emitted('update:filters')?.[0]?.[0]).toMatchObject({
      upstream_host: '',
      platform: 'openai'
    })

    await wrapper.get('[data-test="reset-account-filters"]').trigger('click')
    expect(wrapper.emitted('update:filters')?.[1]?.[0]).toEqual({
      search: 'retained search',
      platform: '',
      type: '',
      status: '',
      privacy_mode: '',
      group: '',
      upstream_host: '',
      page: 4,
      external_scope: 'retained'
    })
    wrapper.unmount()
  })

  it('toggles, displays, clears, and resets has_upstream_balance filter', async () => {
    const wrapper = mount(AccountTableFilters, {
      props: {
        searchQuery: '',
        filters: {
          ...filters(),
          has_upstream_balance: false
        },
        groups: [{ id: 12, name: 'Core pool' } as any],
        'onUpdate:filters': (value: any) => wrapper.setProps({ filters: value })
      },
      global: { stubs }
    })

    await wrapper.get('[data-test="account-has-upstream-balance-toggle"]').trigger('click')
    await nextTick()
    expect(wrapper.emitted('update:filters')?.[0]?.[0]).toMatchObject({
      has_upstream_balance: true
    })
    expect(wrapper.find('[data-filter-key="has_upstream_balance"]').exists()).toBe(true)

    await wrapper.get('[data-filter-key="has_upstream_balance"]').trigger('click')
    await nextTick()
    expect(wrapper.emitted('update:filters')?.[1]?.[0]).toMatchObject({
      has_upstream_balance: false
    })
    expect(wrapper.find('[data-filter-key="has_upstream_balance"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('integrates active filter summary into the expanded tray and marks idle state inside dashboard frame', async () => {
    const FrameHost = defineComponent({
      setup() {
        provideDashboardFrame()
        return () =>
          h(AccountTableFilters, {
            searchQuery: '',
            filters: {
              platform: '',
              type: '',
              status: '',
              privacy_mode: '',
              group: '',
              has_upstream_balance: false
            },
            groups: [{ id: 12, name: 'Core pool' } as any]
          })
      }
    })

    const idleWrapper = mount(FrameHost, {
      global: { stubs: { ...stubs, PageToolbar: true } }
    })
    expect(idleWrapper.get('.account-table-filters').classes()).toContain('account-table-filters--idle')
    expect(idleWrapper.get('[data-test="account-filter-tray"]').classes()).not.toContain('account-filter-tray--inline-toolbar')
    idleWrapper.unmount()

    const activeWrapper = mountFilters()
    const tray = activeWrapper.get('[data-test="account-filter-tray"]')
    expect(activeWrapper.get('.account-table-filters').classes()).not.toContain('account-table-filters--idle')
    expect(tray.classes()).toContain('account-filter-tray--summary-only')
    expect(tray.classes()).not.toContain('account-filter-tray--expanded')
    expect(activeWrapper.get('.account-filter-summary').classes()).not.toContain('account-filter-summary--attached')

    await activeWrapper.get('.account-filter-toggle').trigger('click')
    await nextTick()

    expect(tray.classes()).toContain('account-filter-tray--expanded')
    expect(tray.classes()).not.toContain('account-filter-tray--summary-only')
    expect(activeWrapper.get('.account-filter-summary').classes()).toContain('account-filter-summary--attached')
    activeWrapper.unmount()

    const embeddedWrapper = mount(AccountTableFilters, {
      props: {
        searchQuery: '',
        filters: { platform: '', type: '', status: '', group: '' },
        groups: [{ id: 12, name: 'Core pool' } as any],
        embedded: true,
        hidePrivacyMode: true
      },
      global: { stubs }
    })
    expect(embeddedWrapper.get('.account-table-filters').classes()).not.toContain('account-table-filters--idle')
    expect(embeddedWrapper.get('[data-test="account-filter-tray"]').classes()).toContain('account-filter-tray--inline-toolbar')
    expect(embeddedWrapper.get('#account-advanced-filters').classes()).toContain('account-filter-panel--no-privacy')
    embeddedWrapper.unmount()
  })
})
