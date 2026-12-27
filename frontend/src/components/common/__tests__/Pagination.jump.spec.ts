import { readFileSync } from 'node:fs'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import Pagination from '../Pagination.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
enableAutoUnmount(afterEach)

function mountPagination() {
  return mount(Pagination, {
    props: { total: 200, page: 1, pageSize: 20, showJump: true, showPageSizeSelector: false },
    global: { stubs: { Icon: true } }
  })
}

describe('pagination jump input', () => {
  it.each(['click', 'enter'])('jumps to the entered numeric page using %s', async (action) => {
    const wrapper = mountPagination()
    const input = wrapper.get('input[type="number"]')
    await input.setValue('3')
    if (action === 'click') await wrapper.get('[data-test="pagination-jump"]').trigger('click')
    else await input.trigger('keyup', { key: 'Enter' })
    expect(wrapper.emitted('update:page')).toEqual([[3]])
    expect((input.element as HTMLInputElement).value).toBe('')
  })

  it('clamps an entered page to the last page', async () => {
    const wrapper = mountPagination()
    await wrapper.get('input').setValue('99')
    await wrapper.get('[data-test="pagination-jump"]').trigger('click')
    expect(wrapper.emitted('update:page')).toEqual([[10]])
  })

  it('ignores an empty jump input', async () => {
    const wrapper = mountPagination()
    await wrapper.get('[data-test="pagination-jump"]').trigger('click')
    expect(wrapper.emitted('update:page')).toBeUndefined()
  })
})

describe('pagination page buttons', () => {
  function mountAt(page: number) {
    return mount(Pagination, { props: { total: 200, page, pageSize: 20, showPageSizeSelector: false } })
  }

  it('marks the current page and emits the chosen page', async () => {
    const wrapper = mountAt(1)
    expect(wrapper.get('button[aria-current="page"]').text()).toBe('1')
    await wrapper.findAll('button[aria-label="pagination.goToPage"]').find(button => button.text() === '2')!.trigger('click')
    expect(wrapper.emitted('update:page')?.[0]).toEqual([2])
  })

  it('disables previous on the first page and next on the last page', async () => {
    const first = mountAt(1)
    expect(first.get('button[aria-label="pagination.previous"]').attributes('disabled')).toBeDefined()
    await first.get('button[aria-label="pagination.next"]').trigger('click')
    expect(first.emitted('update:page')).toEqual([[2]])

    const last = mountAt(10)
    expect(last.get('button[aria-label="pagination.next"]').attributes('disabled')).toBeDefined()
    await last.get('button[aria-label="pagination.previous"]').trigger('click')
    expect(last.emitted('update:page')).toEqual([[9]])
  })

  it('keeps the first and last pages reachable around an ellipsis', () => {
    const wrapper = mountAt(5)
    const labels = wrapper.findAll('nav button').map(button => button.text()).filter(Boolean)
    expect(labels[0]).toBe('1')
    expect(labels.at(-1)).toBe('10')
    expect(wrapper.text()).toContain('...')
  })

  it('marks desktop pagination for 44px coarse-pointer tap targets', () => {
    const wrapper = mountAt(1)
    expect(wrapper.get('nav[aria-label="pagination.page"]').classes()).toContain('pagination-desktop')

    const sfc = readFileSync('src/components/common/Pagination.vue', 'utf8')
    expect(sfc).toMatch(/@media\s*\(pointer:\s*coarse\)\s*\{[\s\S]*\.pagination-desktop\s*:deep\(button\)\s*\{[\s\S]*min-height:\s*2\.75rem;[\s\S]*min-width:\s*2\.75rem;/s)
  })

  it('shows total results on mobile and lets the user jump or change page size from the sheet', async () => {
    const wrapper = mount(Pagination, {
      attachTo: document.body,
      props: { total: 200, page: 1, pageSize: 20, pageSizeOptions: [10, 20, 50], showJump: true, showPageSizeSelector: true }
    })

    expect(wrapper.get('[data-test="pagination-mobile-total"]').text()).toContain('200')
    await wrapper.get('[data-test="pagination-mobile-sheet-trigger"]').trigger('click')
    await wrapper.vm.$nextTick()

    const jumpInput = document.body.querySelector<HTMLInputElement>('[data-test="pagination-mobile-jump-input"]')
    expect(jumpInput).not.toBeNull()
    const closeButton = document.body.querySelector<HTMLButtonElement>('[data-slot="close"]')
    expect(closeButton?.getAttribute('aria-label')).toBe('common.close')
    jumpInput!.value = '4'
    jumpInput!.dispatchEvent(new Event('input'))
    await wrapper.vm.$nextTick()
    document.body.querySelector<HTMLButtonElement>('[data-test="pagination-mobile-jump-submit"]')!.click()
    await wrapper.vm.$nextTick()
    expect(wrapper.emitted('update:page')).toEqual([[4]])

    await wrapper.get('[data-test="pagination-mobile-sheet-trigger"]').trigger('click')
    await wrapper.vm.$nextTick()
    document.body.querySelector<HTMLButtonElement>('[data-test="pagination-mobile-size-50"]')!.click()
    await wrapper.vm.$nextTick()
    expect(wrapper.emitted('update:pageSize')).toEqual([[50]])

    await wrapper.get('[data-test="pagination-mobile-sheet-trigger"]').trigger('click')
    await wrapper.vm.$nextTick()
    expect(document.body.querySelector('[data-slot="content"]')?.getAttribute('data-state')).toBe('open')
    const dismissButton = document.body.querySelector<HTMLButtonElement>('[data-slot="close"]')
    expect(dismissButton).not.toBeNull()
    dismissButton!.click()
    await wrapper.vm.$nextTick()
    expect(document.body.querySelector('[data-slot="content"]')?.getAttribute('data-state')).toBe('closed')

    wrapper.unmount()
  })
})
