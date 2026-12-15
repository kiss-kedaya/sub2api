import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import ModelTagInput from '../ModelTagInput.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
enableAutoUnmount(afterEach)

function pressTab(input: Element, shiftKey = false) {
  const event = new KeyboardEvent('keydown', { key: 'Tab', shiftKey, bubbles: true, cancelable: true })
  input.dispatchEvent(event)
  return event
}

describe('model tag keyboard navigation', () => {
  it.each([false, true])('allows leaving an empty input with Tab (shift: %s)', (shift) => {
    const wrapper = mount(ModelTagInput, { props: { models: ['gpt-4o'] } })
    expect(pressTab(wrapper.get('input').element, shift).defaultPrevented).toBe(false)
    expect(wrapper.emitted('update:models')).toBeUndefined()
  })

  it('allows leaving a whitespace-only input', async () => {
    const wrapper = mount(ModelTagInput, { props: { models: [] } })
    await wrapper.get('input').setValue('   ')
    expect(pressTab(wrapper.get('input').element).defaultPrevented).toBe(false)
    expect(wrapper.emitted('update:models')).toBeUndefined()
  })

  it('still commits a pending model with Tab, then allows the next Tab to leave', async () => {
    const wrapper = mount(ModelTagInput, { props: { models: ['gpt-4o'] } })
    const input = wrapper.get('input')
    await input.setValue('gpt-4.1')
    expect(pressTab(input.element).defaultPrevented).toBe(true)
    await nextTick()
    expect(wrapper.emitted('update:models')).toEqual([[['gpt-4o', 'gpt-4.1']]])
    expect((input.element as HTMLInputElement).value).toBe('')
    expect(pressTab(input.element).defaultPrevented).toBe(false)
  })

  it('commits trimmed unique models on Enter, ignores IME composition, and deduplicates batch paste', async () => {
    const wrapper = mount(ModelTagInput, { props: { models: ['gpt-4o'] } })
    const input = wrapper.get('input')

    // IME composition Enter must not commit premature input
    await input.setValue('claude')
    const imeEvent = new KeyboardEvent('keydown', { key: 'Enter', isComposing: true, bubbles: true, cancelable: true })
    input.element.dispatchEvent(imeEvent)
    await nextTick()
    expect(wrapper.emitted('update:models')).toBeUndefined()

    // Normal Enter trims and commits
    await input.setValue('  claude-sonnet-4  ')
    await input.trigger('keydown.enter')
    expect(wrapper.emitted('update:models')).toEqual([[['gpt-4o', 'claude-sonnet-4']]])
    expect((input.element as HTMLInputElement).value).toBe('')

    // Duplicate entry clears without re-emitting
    await input.setValue('gpt-4o')
    await input.trigger('keydown.enter')
    expect(wrapper.emitted('update:models')).toHaveLength(1)
    expect((input.element as HTMLInputElement).value).toBe('')

    // Batch paste splits by comma, newline, semicolon and deduplicates
    const pasteEvent = new Event('paste', { bubbles: true, cancelable: true }) as ClipboardEvent
    Object.defineProperty(pasteEvent, 'clipboardData', {
      value: { getData: () => 'gpt-4o, gemini-2.5-pro\n deepseek-r1 ; gemini-2.5-pro' },
    })
    input.element.dispatchEvent(pasteEvent)
    await nextTick()
    expect(pasteEvent.defaultPrevented).toBe(true)
    expect(wrapper.emitted('update:models')?.[1]).toEqual([['gpt-4o', 'gemini-2.5-pro', 'deepseek-r1']])
  })

  it('commits pending value on blur and deletes a tag via the UInputTags delete button', async () => {
    const wrapper = mount(ModelTagInput, { props: { models: ['gpt-4o', 'gpt-4.1'] } })
    const input = wrapper.get('input')

    await input.setValue('  o3-mini  ')
    await input.trigger('blur')
    expect(wrapper.emitted('update:models')?.[0]).toEqual([['gpt-4o', 'gpt-4.1', 'o3-mini']])

    const deleteButtons = wrapper.findAll('[data-slot="itemDelete"]')
    expect(deleteButtons).toHaveLength(2)
    await deleteButtons[0].trigger('click')
    expect(wrapper.emitted('update:models')?.[1]).toEqual([['gpt-4.1']])
  })
})
