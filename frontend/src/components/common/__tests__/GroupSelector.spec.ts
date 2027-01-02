import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import GroupSelector from '../GroupSelector.vue'
import { bodyFindAll } from './overlay-helpers'

const authState = { isSimpleMode: false }

vi.mock('@/stores', () => ({ useAuthStore: () => authState }))
vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

afterEach(() => {
  document.body.innerHTML = ''
})
enableAutoUnmount(afterEach)

const groups = [
  { id: 1, name: 'Basic', platform: 'anthropic', status: 'active' },
  { id: 2, name: 'Composite', platform: 'composite', status: 'active' },
  { id: 3, name: 'OpenAI', platform: 'openai', status: 'active' },
  { id: 4, name: 'Gemini', platform: 'gemini', status: 'active' },
  { id: 5, name: 'Antigravity', platform: 'antigravity', status: 'active' },
  { id: 6, name: 'DeepSeek', platform: 'deepseek', status: 'active' }
] as any

const mountSelector = (propsOrModelValue: number[] | Record<string, unknown> = []) => {
  const extraProps = Array.isArray(propsOrModelValue)
    ? { modelValue: propsOrModelValue }
    : propsOrModelValue
  return mount(GroupSelector, {
    attachTo: document.body,
    props: {
      modelValue: [],
      groups,
      'onUpdate:modelValue': (value: number[]) => wrapper?.setProps({ modelValue: value }),
      ...extraProps
    } as any,
    global: { stubs: { GroupBadge: { props: ['name'], template: '<span>{{ name }}</span>' }, Icon: true } }
  })
}
let wrapper: ReturnType<typeof mountSelector> | undefined

// The options live in a Nuxt UI menu teleported to <body>.
async function openOptions(target: ReturnType<typeof mountSelector>) {
  await target.get('[data-test="group-selector"]').trigger('click')
  await flushPromises()
  return bodyFindAll('[role="option"]')
}

describe('GroupSelector simple-mode binding policy', () => {
  beforeEach(() => { authState.isSimpleMode = false; wrapper = undefined })

  it('hides composite groups in simple mode and preserves basic groups', async () => {
    authState.isSimpleMode = true
    wrapper = mountSelector()
    const options = (await openOptions(wrapper)).map((option) => option.text())
    expect(options.join(' ')).toContain('Basic')
    expect(options.join(' ')).not.toContain('Composite')
  })

  it('keeps composite groups available in advanced mode', async () => {
    wrapper = mountSelector()
    const options = (await openOptions(wrapper)).map((option) => option.text())
    expect(options.join(' ')).toContain('Composite')
  })

  it('cleans hidden historical composite IDs while preserving visible selections', () => {
    authState.isSimpleMode = true
    const selector = mountSelector([1, 2])
    expect(selector.emitted('update:modelValue')).toEqual([[[1]]])
  })

  it('toggles a group from the menu and shows selected groups on the trigger', async () => {
    wrapper = mountSelector([1])
    expect(wrapper.get('[data-test="group-selector"]').text()).toContain('Basic')
    const composite = (await openOptions(wrapper)).find((option) => option.text().includes('Composite'))!
    await composite.trigger('click')
    await flushPromises()
    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual([[1, 2]])
    expect(wrapper.get('[data-test="group-selector"]').text()).toContain('Composite')
  })

  it('renders cleanly when modelValue is undefined', () => {
    wrapper = mount(GroupSelector, {
      props: { modelValue: undefined as unknown as number[], groups },
      global: { stubs: { GroupBadge: { props: ['name'], template: '<span>{{ name }}</span>' }, Icon: true } }
    })
    expect(wrapper.get('[data-test="group-selector"]').exists()).toBe(true)
  })
})

describe('GroupSelector platform compatibility', () => {
  beforeEach(() => { authState.isSimpleMode = false; wrapper = undefined })

  it('filters by single openai platform keeping openai, gemini (6531df29bf), and composite', async () => {
    wrapper = mountSelector({ platforms: ['openai', 'openai'] })
    const text = (await openOptions(wrapper)).map((option) => option.text()).join(' ')
    expect(text).toContain('OpenAI')
    expect(text).toContain('Gemini')
    expect(text).toContain('Composite')
    expect(text).not.toContain('Basic')
    expect(text).not.toContain('Antigravity')
  })

  it('keeps intersection of compatible groups for multiple platforms', async () => {
    wrapper = mountSelector({ platforms: ['openai', 'anthropic'] })
    const mixedText = (await openOptions(wrapper)).map((option) => option.text()).join(' ')
    expect(mixedText).toContain('Composite')
    expect(mixedText).not.toContain('OpenAI')
    expect(mixedText).not.toContain('Basic')
    expect(mixedText).not.toContain('Gemini')
    wrapper.unmount()

    // openai + deepseek both support gemini & composite per fork 6531df29bf
    wrapper = mountSelector({ platforms: ['openai', 'deepseek'] })
    const compatText = (await openOptions(wrapper)).map((option) => option.text()).join(' ')
    expect(compatText).toContain('Gemini')
    expect(compatText).toContain('Composite')
    expect(compatText).not.toContain('OpenAI')
    expect(compatText).not.toContain('DeepSeek')
    wrapper.unmount()

    authState.isSimpleMode = true
    wrapper = mountSelector({ platforms: ['openai', 'anthropic'] })
    const options = await openOptions(wrapper)
    expect(options).toHaveLength(0)
  })

  it('handles antigravity mixedScheduling and prunes incompatible IDs', async () => {
    wrapper = mountSelector({ modelValue: [1, 4, 5, 99], platforms: ['antigravity'], mixedScheduling: true })
    const text = (await openOptions(wrapper)).map((option) => option.text()).join(' ')
    expect(text).toContain('Antigravity')
    expect(text).toContain('Basic')
    expect(text).toContain('Gemini')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()

    await wrapper.setProps({ mixedScheduling: false })
    await flushPromises()
    expect(wrapper.emitted('update:modelValue')).toEqual([[[5, 99]]])
  })

  it('prunes known incompatible IDs when target platforms change', async () => {
    wrapper = mountSelector({ modelValue: [1, 2, 3, 99], platform: 'openai' })
    expect(wrapper.emitted('update:modelValue')).toEqual([[[2, 3, 99]]])

    await wrapper.setProps({ modelValue: [2, 3, 99], platform: undefined, platforms: ['openai', 'anthropic'] })
    await flushPromises()
    const emitted = wrapper.emitted('update:modelValue') ?? []
    expect(emitted[emitted.length - 1]).toEqual([[2, 99]])
  })

  it('preserves strictPlatformMatch for subsite self-operated selectors', async () => {
    wrapper = mountSelector({ platform: 'openai', strictPlatformMatch: true })
    const text = (await openOptions(wrapper)).map((option) => option.text()).join(' ')
    expect(text).toContain('OpenAI')
    expect(text).not.toContain('Gemini')
    expect(text).not.toContain('Composite')
  })
})
