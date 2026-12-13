import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'

import SearchInput from '../SearchInput.vue'

vi.mock('@vueuse/core', async () => {
  const actual = await vi.importActual<typeof import('@vueuse/core')>('@vueuse/core')
  return {
    ...actual,
    useDebounceFn: (fn: (value: string) => void) => fn,
  }
})

describe('SearchInput autofill contract', () => {
  // Key 列表页搜索框：浏览器曾把登录账号自动填进来（密码管理器把页面里的
  // password 输入框当成登录表单，把账号塞进了最近的文本输入框）。
  it('renders a search input that password managers must leave alone', () => {
    const wrapper = mount(SearchInput, { props: { modelValue: '' } })
    const input = wrapper.get('input')
    expect(input.attributes('type')).toBe('search')
    expect(input.attributes('enterkeyhint')).toBe('search')
    expect(input.attributes('name')).toBe('list-search')
    expect(input.attributes('autocomplete')).toBe('off')
    expect(input.attributes('autocorrect')).toBe('off')
    expect(input.attributes('autocapitalize')).toBe('off')
    expect(input.attributes('data-lpignore')).toBe('true')
    expect(input.attributes('data-1p-ignore')).toBe('true')
    expect(input.attributes('data-form-type')).toBe('other')
    expect(input.attributes('spellcheck')).toBe('false')
    expect(input.attributes('readonly')).toBeDefined()
    wrapper.unmount()
  })

  it('unlocks readonly on user interaction and re-locks when blurred empty', async () => {
    const wrapper = mount(SearchInput, { props: { modelValue: '' } })
    const input = wrapper.get('input')

    expect(input.attributes('readonly')).toBeDefined()

    await input.trigger('pointerdown')
    expect(input.attributes('readonly')).toBeUndefined()

    await input.trigger('blur')
    expect(input.attributes('readonly')).toBeDefined()

    await input.trigger('focus')
    expect(input.attributes('readonly')).toBeUndefined()

    await wrapper.setProps({ modelValue: 'prod-key' })
    await input.trigger('blur')
    expect(input.attributes('readonly')).toBeUndefined()

    wrapper.unmount()
  })

  it('renders a single accessible clear button only when non-empty and clears immediately on click', async () => {
    const wrapper = mount(SearchInput, { props: { modelValue: '' } })
    expect(wrapper.findAll('button')).toHaveLength(0)

    await wrapper.setProps({ modelValue: 'noreply@example.test' })
    const clearButtons = wrapper.findAll('button')
    expect(clearButtons).toHaveLength(1)
    const clearBtn = wrapper.get('[data-testid="search-input-clear"]')
    expect(clearBtn.attributes('aria-label')).toBeTruthy()

    const inputClasses = wrapper.get('input').classes()
    expect(inputClasses).toContain('pe-9')
    expect(inputClasses).toContain('focus:outline-none')
    expect(inputClasses).toContain('focus-visible:outline-offset-0')

    await clearBtn.trigger('click')
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual([''])
    expect(wrapper.emitted('search')?.at(-1)).toEqual([''])

    wrapper.unmount()
  })

  it('unlocks readonly input even when tapping the outer container/icon and flushes immediately on Enter', async () => {
    const wrapper = mount(SearchInput, { props: { modelValue: '' } })
    const input = wrapper.get('input')
    expect(input.attributes('readonly')).toBeDefined()

    // Simulate mobile touch on wrapper/icon (target is not the <input> element itself)
    await wrapper.trigger('touchstart')
    expect(input.attributes('readonly')).toBeUndefined()
    expect((input.element as HTMLInputElement).readOnly).toBe(false)

    await wrapper.setProps({ modelValue: '#42001' })

    // IME composing Enter must not prematurely submit
    await input.trigger('keydown.enter', { isComposing: true })
    expect(wrapper.emitted('submit')).toBeUndefined()

    // Pressing Enter / mobile Search flushes search + submit immediately
    await input.trigger('keydown.enter')
    expect(wrapper.emitted('search')?.at(-1)).toEqual(['#42001'])
    expect(wrapper.emitted('submit')?.at(-1)).toEqual(['#42001'])

    wrapper.unmount()
  })

  it('supports controlSize="lg" to align height and radius with default Select controls', () => {
    const defaultWrapper = mount(SearchInput, { props: { modelValue: '' } })
    expect(defaultWrapper.get('input').classes()).toContain('rounded-lg')
    defaultWrapper.unmount()

    const lgWrapper = mount(SearchInput, { props: { modelValue: '', controlSize: 'lg' } })
    expect(lgWrapper.get('input').classes()).toEqual(expect.arrayContaining(['h-10', 'rounded-xl']))
    lgWrapper.unmount()
  })
})
