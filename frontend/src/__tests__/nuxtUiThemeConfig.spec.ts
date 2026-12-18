import { afterEach, describe, expect, it } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import UBadge from '@nuxt/ui/components/Badge.vue'
import UCard from '@nuxt/ui/components/Card.vue'
import UEmpty from '@nuxt/ui/components/Empty.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import UModal from '@nuxt/ui/components/Modal.vue'
import USlideover from '@nuxt/ui/components/Slideover.vue'
import USwitch from '@nuxt/ui/components/Switch.vue'

enableAutoUnmount(afterEach)

const classesOf = (el: { classes: () => string[] } | Element) =>
  'classes' in el ? el.classes().join(' ') : Array.from(el.classList).join(' ')

describe('Global Nuxt UI theme slots (nuxt-ui.config.ts)', () => {
  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('applies cursor-pointer alongside the switch contrast matrix', () => {
    const wrapper = mount(USwitch, { props: { modelValue: false } })
    const classes = classesOf(wrapper.get('[role="switch"]'))
    expect(classes).toContain('cursor-pointer')
    expect(classes).toContain('data-[state=checked]:bg-primary')
    expect(classes).toContain('data-[state=unchecked]:border-accented')
  })

  it('refines UCard, UEmpty, UBadge and UInput global default slots without dropping base behaviour', () => {
    const card = mount(UCard, { props: { title: 'Billing', description: 'Summary' }, slots: { default: 'Body' } })
    expect(classesOf(card.get('[data-slot="root"]'))).toContain('rounded-xl')
    expect(classesOf(card.get('[data-slot="root"]'))).toContain('shadow-none')
    expect(classesOf(card.get('[data-slot="root"]'))).toContain('ring-default')
    expect(classesOf(card.get('[data-slot="title"]'))).toContain('text-pretty')
    expect(classesOf(card.get('[data-slot="description"]'))).toContain('text-pretty')

    const empty = mount(UEmpty, { props: { title: 'No records', description: 'Nothing here yet' } })
    expect(classesOf(empty.get('[data-slot="root"]'))).toContain('rounded-xl')
    expect(classesOf(empty.get('[data-slot="root"]'))).toContain('shadow-none')
    expect(classesOf(empty.get('[data-slot="title"]'))).toContain('text-pretty')
    expect(classesOf(empty.get('[data-slot="description"]'))).toContain('text-pretty')

    const badge = mount(UBadge, { props: { label: '99.9%' } })
    expect(classesOf(badge.element)).toContain('tabular-nums')
    expect(classesOf(badge.element)).toContain('shadow-none')

    const xsBadge = mount(UBadge, { props: { label: '23 启用', size: 'xs' } })
    expect(classesOf(xsBadge.element)).toContain('text-[11px]/4')
    expect(classesOf(xsBadge.element)).not.toContain('text-[8px]/3')

    const smBadge = mount(UBadge, { props: { label: '活跃', size: 'sm' } })
    expect(classesOf(smBadge.element)).toContain('text-xs/4')
    expect(classesOf(smBadge.element)).not.toContain('text-[10px]/3')

    const input = mount(UInput, { props: { modelValue: 'test' } })
    const inputClasses = classesOf(input.get('input'))
    expect(inputClasses).toContain('rounded-lg')
    expect(inputClasses).toContain('shadow-none')
    expect(inputClasses).toContain('ring-accented')
  })

  it('merges UModal and USlideover default slots while preserving layout width variants', async () => {
    const modal = mount(UModal, {
      attachTo: document.body,
      props: { open: true, title: 'Confirm', description: 'Check details' },
      slots: { body: '<p>Modal body</p>' },
    })
    await flushPromises()
    const modalContent = document.body.querySelector('[role="dialog"][data-slot="content"]')
    expect(modalContent).not.toBeNull()
    const modalClasses = classesOf(modalContent!)
    expect(modalClasses).toContain('rounded-2xl')
    expect(modalClasses).toContain('shadow-none')
    expect(modalClasses).toContain('ring-1')
    expect(modalClasses).toContain('ring-default')
    expect(modalClasses).toContain('max-w-lg')
    expect(classesOf(modalContent!.querySelector('[data-slot="title"]')!)).toContain('text-pretty')
    expect(classesOf(modalContent!.querySelector('[data-slot="description"]')!)).toContain('text-pretty')
    modal.unmount()

    const slideover = mount(USlideover, {
      attachTo: document.body,
      props: { open: true, inset: true, title: 'Inspector', description: 'Live panel' },
      slots: { body: '<p>Slideover body</p>' },
    })
    await flushPromises()
    const slideoverContent = document.body.querySelector('[role="dialog"][data-slot="content"]')
    expect(slideoverContent).not.toBeNull()
    const slideoverClasses = classesOf(slideoverContent!)
    expect(slideoverClasses).toContain('rounded-2xl')
    expect(slideoverClasses).toContain('sm:shadow-none')
    expect(slideoverClasses).toContain('sm:ring-1')
    expect(slideoverClasses).toContain('ring-default')
    expect(classesOf(slideoverContent!.querySelector('[data-slot="title"]')!)).toContain('text-pretty')
    slideover.unmount()
  })
})
