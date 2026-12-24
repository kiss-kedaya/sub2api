import { mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'

import Select from '../Select.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key }),
  }
})

let unmountWrapper: (() => void) | undefined

const openSelect = async (props: Record<string, unknown> = {}, slots: Record<string, string> = {}) => {
  const wrapper = mount(Select, {
    props: {
      modelValue: null,
      options: [
        {
          value: 'example',
          label: 'very-long-unbroken-option-value-that-must-not-overflow',
        },
      ],
      ...props,
    },
    slots,
  })
  unmountWrapper = () => wrapper.unmount()

  await wrapper.get('button').trigger('click')
  await nextTick()

  return { wrapper, dropdown: document.body.querySelector<HTMLElement>('.select-dropdown-portal') }
}

const optionLabels = (dropdown: HTMLElement | null) =>
  [...(dropdown?.querySelectorAll('[role="option"]') ?? [])].map((el) => el.textContent?.trim())

afterEach(() => {
  unmountWrapper?.()
  unmountWrapper = undefined
  document.body.innerHTML = ''
  vi.useRealTimers()
  vi.restoreAllMocks()
})

// The menu is a Nuxt UI SelectMenu positioned by floating-ui (jsdom has no layout), so these check
// the constraints it is given rather than computed pixel positions.
describe('Select dropdown viewport constraints', () => {
  it('keeps the 200px (or trigger-width) minimum width and grows to fit long options', async () => {
    const { dropdown } = await openSelect()

    expect(dropdown).not.toBeNull()
    expect(dropdown!.classList).toContain('w-max')
    expect(dropdown!.classList).toContain('min-w-[min(max(200px,var(--reka-combobox-trigger-width)),calc(100vw-16px))]')
  })

  it('never grows wider than the viewport minus the 8px safe padding on each side', async () => {
    const { dropdown } = await openSelect()

    expect(dropdown!.classList).toContain('max-w-[calc(100vw-16px)]')
  })

  it('keeps 8px from the viewport edges when the trigger sits near or past them', async () => {
    const { wrapper } = await openSelect()

    expect(wrapper.findComponent({ name: 'ComboboxContent' }).props('collisionPadding')).toBe(8)
  })

  it('opens below the trigger and stacks above page chrome', async () => {
    const { wrapper, dropdown } = await openSelect()

    expect(wrapper.findComponent({ name: 'ComboboxContent' }).props('side')).toBe('bottom')
    expect(dropdown!.classList).toContain('z-[60]')
  })
})

describe('Select values and options', () => {
  it('keeps empty-string, null, zero and false values distinct', async () => {
    const options = [
      { value: '', label: 'All' },
      { value: null, label: 'None' },
      { value: 0, label: 'Zero' },
      { value: false, label: 'Off' },
    ]
    const { wrapper, dropdown } = await openSelect({ modelValue: '', options })

    expect(optionLabels(dropdown)).toEqual(['All', 'None', 'Zero', 'Off'])
    const all = dropdown!.querySelectorAll<HTMLElement>('[role="option"]')
    expect([...all].map((el) => el.getAttribute('aria-selected'))).toEqual(['true', 'false', 'false', 'false'])

    all[2].click()
    await nextTick()
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual([0])
    expect(wrapper.emitted('change')?.at(-1)).toEqual([0, { value: 0, label: 'Zero' }])
  })

  it('shows group headers as labels and does not select disabled options', async () => {
    const options = [
      { kind: 'group', value: 'g', label: 'Anthropic' },
      { value: 'a', label: 'Claude', disabled: true },
      { value: 'b', label: 'Opus' },
    ]
    const { wrapper, dropdown } = await openSelect({ options })

    expect(dropdown!.textContent).toContain('Anthropic')
    expect(optionLabels(dropdown)).toEqual(['Claude', 'Opus'])
    dropdown!.querySelector<HTMLElement>('[role="option"]')!.click()
    await nextTick()
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
  })

  it('shows the placeholder until a matching option is selected', () => {
    const wrapper = mount(Select, { props: { modelValue: 'missing', options: [{ value: 'a', label: 'Alpha' }], placeholder: 'Pick one' } })
    unmountWrapper = () => wrapper.unmount()

    expect(wrapper.get('button').text()).toContain('Pick one')
  })

  it('clears to null from the trigger without opening the menu', async () => {
    const wrapper = mount(Select, { props: { modelValue: 'a', clearable: true, options: [{ value: 'a', label: 'Alpha' }] } })
    unmountWrapper = () => wrapper.unmount()

    await wrapper.get('[aria-label="Clear selection"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')).toEqual([[null]])
    expect(wrapper.emitted('change')).toEqual([[null, null]])
    expect(document.body.querySelector('.select-dropdown-portal')).toBeNull()
  })

  it('offers the typed query first in creatable mode', async () => {
    const options = [{ value: 'claude-opus', label: 'claude-opus' }]
    const { wrapper, dropdown } = await openSelect({ options, searchable: true, creatable: true, creatablePrefix: 'Use' })

    const input = dropdown!.querySelector<HTMLInputElement>('.select-search-input')!
    input.value = '  gpt-6 '
    input.dispatchEvent(new Event('input'))
    await nextTick()

    expect(optionLabels(dropdown)[0]).toBe('Use "gpt-6"')
    dropdown!.querySelector<HTMLElement>('[role="option"]')!.click()
    await nextTick()
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual(['gpt-6'])
  })

  it('renders custom option and selected slots', async () => {
    const { wrapper, dropdown } = await openSelect(
      { modelValue: 'example' },
      {
        option: '<template #option="{ option, selected }"><span class="custom-row">{{ option.label }}{{ selected ? " *" : "" }}</span></template>',
        selected: '<template #selected="{ option }"><b class="custom-value">{{ option?.label }}</b></template>',
      }
    )

    expect(wrapper.get('.custom-value').text()).toBe('very-long-unbroken-option-value-that-must-not-overflow')
    expect(dropdown!.querySelector('.custom-row')?.textContent).toBe('very-long-unbroken-option-value-that-must-not-overflow *')
  })

  it('shows a search box only for more than five options in auto mode', async () => {
    const few = await openSelect({ options: Array.from({ length: 5 }, (_, i) => ({ value: i, label: `Option ${i}` })) })
    expect(few.dropdown!.querySelector('.select-search-input')).toBeNull()
    unmountWrapper?.()
    document.body.innerHTML = ''

    const many = await openSelect({ options: Array.from({ length: 6 }, (_, i) => ({ value: i, label: `Option ${i}` })) })
    expect(many.dropdown!.querySelector('.select-search-input')).not.toBeNull()
  })

  it('opens without any network request', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch')
    await openSelect({ clearable: true, modelValue: 'example', searchable: true })
    await new Promise((resolve) => setTimeout(resolve, 0))

    expect(fetchSpy).not.toHaveBeenCalled()
  })
})

describe('Select multiple mode', () => {
  it('renders UBadge chips with +N overflow for number[] and string[] selections', async () => {
    const numberOptions = [
      { value: 1, label: 'Alpha' },
      { value: 2, label: 'Beta' },
      { value: 3, label: 'Gamma' },
      { value: 4, label: 'Delta' },
    ]
    const numWrapper = mount(Select, {
      props: {
        multiple: true,
        modelValue: [1, 2, 3, 4],
        options: numberOptions,
      },
    })
    unmountWrapper = () => numWrapper.unmount()

    const triggerText = numWrapper.get('button').text()
    expect(triggerText).toContain('Alpha')
    expect(triggerText).toContain('Beta')
    expect(triggerText).toContain('Gamma')
    expect(triggerText).not.toContain('Delta')
    expect(triggerText).toContain('+1')

    numWrapper.unmount()

    const strWrapper = mount(Select, {
      props: {
        multiple: true,
        modelValue: ['claude', 'openai'],
        options: [
          { value: 'claude', label: 'Anthropic' },
          { value: 'openai', label: 'OpenAI' },
        ],
      },
    })
    unmountWrapper = () => strWrapper.unmount()

    expect(strWrapper.get('button').text()).toContain('Anthropic')
    expect(strWrapper.get('button').text()).toContain('OpenAI')
  })

  it('clears multiple selection to an empty array without opening the menu', async () => {
    const wrapper = mount(Select, {
      props: {
        multiple: true,
        clearable: true,
        modelValue: [1, 2],
        options: [
          { value: 1, label: 'One' },
          { value: 2, label: 'Two' },
        ],
      },
    })
    unmountWrapper = () => wrapper.unmount()

    await wrapper.get('[aria-label="Clear selection"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')).toEqual([[[]]])
    expect(wrapper.emitted('change')).toEqual([[[], []]])
    expect(document.body.querySelector('.select-dropdown-portal')).toBeNull()
  })

  it('preserves already-selected options when local search filters them out', async () => {
    const { wrapper, dropdown } = await openSelect({
      multiple: true,
      searchable: true,
      modelValue: [1],
      options: [
        { value: 1, label: 'Alpha Group' },
        { value: 2, label: 'Beta Group' },
      ],
    })

    const input = dropdown!.querySelector<HTMLInputElement>('.select-search-input')!
    input.value = 'Beta'
    input.dispatchEvent(new Event('input'))
    await nextTick()

    expect(optionLabels(dropdown)).toEqual(['Beta Group'])
    dropdown!.querySelector<HTMLElement>('[role="option"]')!.click()
    await nextTick()

    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual([[1, 2]])
    expect(wrapper.emitted('change')?.at(-1)?.[0]).toEqual([1, 2])
  })

  it('preserves previously selected options across remote search pages when multiple + remote are combined', async () => {
    const page1 = [
      { value: 'alpha', label: 'Alpha account' },
      { value: 'beta', label: 'Beta account' },
    ]
    const page2 = [{ value: 'gamma', label: 'Gamma account' }]

    const { wrapper, dropdown } = await openSelect({
      multiple: true,
      remote: true,
      modelValue: ['alpha'],
      options: page1,
    })

    expect(wrapper.get('button').text()).toContain('Alpha account')

    await wrapper.setProps({ options: page2 })
    await nextTick()

    expect(wrapper.get('button').text()).toContain('Alpha account')
    expect(optionLabels(dropdown)).toEqual(['Gamma account'])

    dropdown!.querySelector<HTMLElement>('[role="option"]')!.click()
    await nextTick()

    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual([['alpha', 'gamma']])
    expect(wrapper.emitted('change')?.at(-1)).toEqual([
      ['alpha', 'gamma'],
      [
        { value: 'alpha', label: 'Alpha account' },
        { value: 'gamma', label: 'Gamma account' },
      ],
    ])
  })
})

describe('Select remote search', () => {
  const mountRemoteSelect = (props: Record<string, unknown> = {}) => {
    const wrapper = mount(Select, {
      props: {
        modelValue: null,
        remote: true,
        options: [
          { value: 'alpha', label: 'Alpha account' },
          { value: 'beta', label: 'Beta account' },
        ],
        ...props,
      },
    })
    unmountWrapper = () => wrapper.unmount()
    return wrapper
  }

  const openDropdown = async () => {
    const dropdown = document.body.querySelector<HTMLElement>('.select-dropdown-portal')
    expect(dropdown).not.toBeNull()
    return dropdown as HTMLElement
  }

  const typeSearchQuery = async (query: string) => {
    const dropdown = await openDropdown()
    const input = dropdown.querySelector<HTMLInputElement>('.select-search-input')
    expect(input).not.toBeNull()
    input!.value = query
    input!.dispatchEvent(new Event('input'))
    await nextTick()
  }

  it('emits debounced search events and skips local filtering in remote mode', async () => {
    vi.useFakeTimers()
    const wrapper = mountRemoteSelect()
    await wrapper.get('button').trigger('click')
    await nextTick()

    await typeSearchQuery('zzz')

    // 防抖窗口内不触发。
    expect(wrapper.emitted('search')).toBeUndefined()
    await vi.advanceTimersByTimeAsync(300)

    expect(wrapper.emitted('search')).toEqual([['zzz']])
    // 远程模式不做本地过滤：无命中的 query 下选项仍完整展示（由父组件更新 options）。
    const dropdown = await openDropdown()
    const labels = [...dropdown.querySelectorAll('.select-option-label')].map((el) => el.textContent)
    expect(labels).toContain('Alpha account')
    expect(labels).toContain('Beta account')
  })

  it('does not emit search when the dropdown closes and the query resets', async () => {
    vi.useFakeTimers()
    const wrapper = mountRemoteSelect()
    await wrapper.get('button').trigger('click')
    await nextTick()

    await typeSearchQuery('hidden')

    // 关闭下拉：排队中的防抖定时器应被取消，也不应因 query 重置而尾随 emit。
    await wrapper.get('button').trigger('click')
    await nextTick()
    await vi.advanceTimersByTimeAsync(300)

    expect(wrapper.emitted('search')).toBeUndefined()
  })

  it('shows the loading text instead of empty text while loading with no options', async () => {
    const wrapper = mountRemoteSelect({ options: [], loading: true })
    await wrapper.get('button').trigger('click')
    await nextTick()

    const dropdown = await openDropdown()
    expect(dropdown.querySelector('.select-empty')?.textContent).toContain('common.loading')
  })

  it('keeps local filtering and emits nothing when remote is not set', async () => {
    vi.useFakeTimers()
    const wrapper = mount(Select, {
      props: {
        modelValue: null,
        searchable: true,
        options: [
          { value: 'alpha', label: 'Alpha account' },
          { value: 'beta', label: 'Beta account' },
        ],
      },
    })
    unmountWrapper = () => wrapper.unmount()
    await wrapper.get('button').trigger('click')
    await nextTick()

    await typeSearchQuery('alpha')
    await vi.advanceTimersByTimeAsync(300)

    expect(wrapper.emitted('search')).toBeUndefined()
    const dropdown = await openDropdown()
    const labels = [...dropdown.querySelectorAll('.select-option-label')].map((el) => el.textContent)
    expect(labels).toEqual(['Alpha account'])
  })
})

describe('Select option icons', () => {
  it('renders option icons and custom icon classes in both trigger and dropdown options', async () => {
    const options = [
      { value: null, label: 'Personal', icon: 'i-kubai-user' },
      { value: 1, label: 'Team: Alpha', icon: 'i-kubai-users-round', iconClass: 'text-primary' },
    ]
    const { wrapper, dropdown } = await openSelect({ modelValue: null, options })

    const triggerIcon = wrapper.find('.select-value-icon')
    expect(triggerIcon.exists()).toBe(true)
    expect(triggerIcon.classes()).toContain('text-muted')

    const optionIcons = dropdown!.querySelectorAll('.select-option-icon')
    expect(optionIcons).toHaveLength(2)
    expect(optionIcons[0].classList).toContain('text-primary')
    expect(optionIcons[1].classList).toContain('text-primary')

    // Switch to team option and verify trigger picks up its custom iconClass.
    await wrapper.setProps({ modelValue: 1 })
    await nextTick()
    expect(wrapper.find('.select-value-icon').classes()).toContain('text-primary')
  })

  it('does not render option icon nodes when options omit icon', async () => {
    const { wrapper, dropdown } = await openSelect({
      modelValue: 'a',
      options: [
        { value: 'a', label: 'Alpha' },
        { value: 'b', label: 'Beta' },
      ],
    })

    expect(wrapper.find('.select-value-icon').exists()).toBe(false)
    expect(dropdown!.querySelectorAll('.select-option-icon')).toHaveLength(0)
  })

  it('still allows custom #selected slot to override default icon rendering', async () => {
    const { wrapper } = await openSelect(
      {
        modelValue: null,
        options: [{ value: null, label: 'Personal', icon: 'i-kubai-user' }],
      },
      {
        selected: '<template #selected="{ option }"><span class="custom-selected">{{ option?.label }}</span></template>',
      }
    )

    expect(wrapper.find('.custom-selected').exists()).toBe(true)
    expect(wrapper.find('.select-value-icon').exists()).toBe(false)
  })

  it('renders brand PlatformIcon SVG when option specifies platformIcon', async () => {
    const options = [
      { value: '', label: 'All Platforms', icon: 'i-kubai-layers' },
      { value: 'anthropic', label: 'Anthropic', platformIcon: 'anthropic' },
      { value: 'openai', label: 'OpenAI', platformIcon: 'openai' },
    ]
    const { wrapper, dropdown } = await openSelect({ modelValue: 'anthropic', options })

    expect(wrapper.find('.select-value-icon.platform-icon--anthropic').exists()).toBe(true)
    expect(dropdown!.querySelector('.select-option-icon.platform-icon--anthropic')).not.toBeNull()
    expect(dropdown!.querySelector('.select-option-icon.platform-icon--openai')).not.toBeNull()
  })

  it('supports a custom filterOption predicate when searchable', async () => {
    const { dropdown } = await openSelect({
      searchable: true,
      modelValue: null,
      options: [
        { value: 'relay-a.example.com', label: 'relay-a.example.com' },
        { value: 'relay-b.example.com', label: 'relay-b.example.com' },
      ],
      filterOption: (opt: { value: string }, query: string) =>
        opt.value === query.trim().replace(/^https?:\/\//i, '').replace(/\/.*$/, '').toLowerCase(),
    })

    const input = dropdown!.querySelector<HTMLInputElement>('.select-search-input')!
    input.value = 'https://RELAY-A.example.com/v1'
    input.dispatchEvent(new Event('input'))
    await nextTick()

    expect(optionLabels(dropdown)).toEqual(['relay-a.example.com'])
  })
})

describe('Select mobile bottom sheet (<=639px)', () => {
  const originalMatchMedia = window.matchMedia

  afterEach(() => {
    window.matchMedia = originalMatchMedia
  })

  function stubNarrowViewport() {
    window.matchMedia = ((query: string) => ({
      matches: query.includes('max-width: 639px'),
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })) as unknown as typeof window.matchMedia
  }

  it('opens a bottom sheet with 44px rows and multi-select clear/done footer on <=639px viewports', async () => {
    stubNarrowViewport()
    const wrapper = mount(Select, {
      attachTo: document.body,
      props: {
        multiple: true,
        searchable: true,
        modelValue: ['a'],
        options: [
          { value: 'a', label: 'Alpha' },
          { value: 'b', label: 'Beta' },
        ],
      },
    })
    unmountWrapper = () => wrapper.unmount()

    await wrapper.get('[data-test="select-mobile-trigger"]').trigger('click')
    await nextTick()

    const sheet = document.body.querySelector<HTMLElement>('[data-test="select-mobile-sheet"]')
    expect(sheet).not.toBeNull()
    expect(sheet!.querySelector('.select-search-input')).not.toBeNull()

    const options = Array.from(sheet!.querySelectorAll<HTMLButtonElement>('[role="option"]'))
    expect(options).toHaveLength(2)
    expect(options[0].className).toContain('min-h-11')

    options[1].click()
    await nextTick()
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual([['a', 'b']])

    const clearBtn = document.body.querySelector<HTMLButtonElement>('[data-test="select-mobile-clear"]')!
    clearBtn.click()
    await nextTick()
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual([[]])
  })

  it('shares one matchMedia pair across multiple mounted Select instances and debounces local search on >50 options', async () => {
    vi.useFakeTimers()
    const matchMediaSpy = vi.fn((query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    }))
    window.matchMedia = matchMediaSpy as unknown as typeof window.matchMedia

    const manyOptions = Array.from({ length: 60 }, (_, i) => ({
      value: `opt-${i}`,
      label: `Model Option ${i}`,
    }))
    const w1 = mount(Select, { props: { modelValue: 'opt-5', options: manyOptions, searchable: true } })
    const w2 = mount(Select, { props: { modelValue: 'opt-10', options: manyOptions, searchable: true } })
    const w3 = mount(Select, { props: { modelValue: 'opt-20', options: manyOptions, searchable: true } })

    // 3 mounted Select instances share a single pair of matchMedia queries (2 calls total, not 6).
    expect(matchMediaSpy).toHaveBeenCalledTimes(2)
    expect(w1.get('button').text()).toContain('Model Option 5')

    await w1.get('button').trigger('click')
    await nextTick()
    const dropdown = document.body.querySelector<HTMLElement>('.select-dropdown-portal')!
    const input = dropdown.querySelector<HTMLInputElement>('.select-search-input')!
    input.value = 'Model Option 42'
    input.dispatchEvent(new Event('input'))
    await nextTick()

    // Within the 100ms debounce window, the full list is not synchronously re-filtered yet.
    expect(optionLabels(dropdown)).toHaveLength(60)
    await vi.advanceTimersByTimeAsync(100)
    await nextTick()
    expect(optionLabels(dropdown)).toEqual(['Model Option 42'])

    w1.unmount()
    w2.unmount()
    w3.unmount()
  })
})
