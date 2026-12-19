import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ErrorPassthroughRulesModal from '../ErrorPassthroughRulesModal.vue'

const { list, create, update, showError } = vi.hoisted(() => ({ list: vi.fn(), create: vi.fn(), update: vi.fn(), showError: vi.fn() }))
vi.mock('@/api/admin', () => ({ adminAPI: { errorPassthrough: { list, create, update } } }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError, showSuccess: vi.fn() }) }))
vi.mock('vue-i18n', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue-i18n')>(), useI18n: () => ({ t: (key: string) => key }),
}))
enableAutoUnmount(afterEach)
afterEach(() => vi.restoreAllMocks())

const fixture = (name: string) => ({ id: 1, name, priority: 0, enabled: true, error_codes: [502], keywords: [], platforms: [], match_mode: 'any', passthrough_code: true, response_code: null, passthrough_body: true, custom_message: null, skip_monitoring: false, description: null })
type Rows = ReturnType<typeof fixture>[]
const deferred = () => {
  let resolve!: (value: Rows) => void
  let reject!: (error: Error) => void
  const promise = new Promise<Rows>((done, fail) => { resolve = done; reject = fail })
  return { promise, resolve, reject }
}
const open = (show = true) => mount(ErrorPassthroughRulesModal, {
  props: { show },
  global: { stubs: {
    BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' },
    ConfirmDialog: true, Icon: { template: '<span />' },
  } },
})
beforeEach(() => {
  list.mockReset().mockResolvedValue([fixture('initial-row')])
  create.mockReset().mockResolvedValue(fixture('created-row'))
  update.mockReset().mockResolvedValue(fixture('updated-row'))
  showError.mockReset()
  vi.spyOn(console, 'error').mockImplementation(() => {})
})

describe('ErrorPassthroughRulesModal conditional mounting', () => {
  it('loads existing rows when first mounted visible', async () => {
    const wrapper = open()
    await flushPromises()
    expect(list).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('initial-row')
  })

  it('waits while hidden and loads when opened', async () => {
    const wrapper = open(false)
    await flushPromises()
    expect(list).not.toHaveBeenCalled()
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(list).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('initial-row')
  })

  it('ignores a successful load that finishes after closing', async () => {
    const pending = deferred()
    list.mockReturnValueOnce(pending.promise)
    const wrapper = open()
    await wrapper.setProps({ show: false })
    pending.resolve([fixture('closed-row')])
    await flushPromises()
    expect(wrapper.text()).not.toContain('closed-row')
    expect(showError).not.toHaveBeenCalled()
  })

  it.each(['close', 'unmount'] as const)('suppresses a late load error after %s', async (action) => {
    const pending = deferred()
    list.mockReturnValueOnce(pending.promise)
    const wrapper = open()
    if (action === 'close') await wrapper.setProps({ show: false })
    else wrapper.unmount()
    pending.reject(new Error('dismissed-request'))
    await flushPromises()
    expect(showError).not.toHaveBeenCalled()
    expect(console.error).not.toHaveBeenCalled()
  })

  it('keeps the reopened result when the old request finishes later', async () => {
    const pending = deferred()
    list.mockReturnValueOnce(pending.promise).mockResolvedValueOnce([fixture('reopened-row')])
    const wrapper = open()
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await flushPromises()
    pending.resolve([fixture('stale-row')])
    await flushPromises()
    expect(list).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).toContain('reopened-row')
    expect(wrapper.text()).not.toContain('stale-row')
  })

  it('does not clear the new loading state when the old request finishes', async () => {
    const old = deferred()
    const current = deferred()
    list.mockReturnValueOnce(old.promise).mockReturnValueOnce(current.promise)
    const wrapper = open()
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    old.resolve([fixture('stale-row')])
    await flushPromises()
    expect(wrapper.find('.animate-spin').exists()).toBe(true)
    expect(wrapper.text()).not.toContain('stale-row')
    current.resolve([fixture('current-row')])
    await flushPromises()
    expect(wrapper.find('.animate-spin').exists()).toBe(false)
    expect(wrapper.text()).toContain('current-row')
  })

  it('reports a load failure while still visible', async () => {
    list.mockRejectedValueOnce(new Error('visible-request'))
    const wrapper = open()
    await flushPromises()
    expect(showError).toHaveBeenCalledTimes(1)
    expect(wrapper.find('.animate-spin').exists()).toBe(false)
  })
})

describe('ErrorPassthroughRulesModal description payload', () => {
  const openWithDialogs = async (ruleDescription: string | null = 'Old description') => {
    list.mockResolvedValue([{ ...fixture('rule-row'), id: 7, description: ruleDescription }])
    const wrapper = mount(ErrorPassthroughRulesModal, {
      props: { show: false },
      global: { stubs: {
        BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' },
        ConfirmDialog: true, Icon: { template: '<span />' },
      } },
    })
    await wrapper.setProps({ show: true })
    await flushPromises()
    return wrapper
  }

  it.each(['', '   '])('sends empty string when clearing description on edit (%j)', async (value) => {
    const wrapper = await openWithDialogs('Old description')
    await wrapper.get('button[title="common.edit"]').trigger('click')
    const input = wrapper.get('input[placeholder="admin.errorPassthrough.form.descriptionPlaceholder"]')
    expect((input.element as HTMLInputElement).value).toBe('Old description')
    await input.setValue(value)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(showError).not.toHaveBeenCalled()
    expect(update).toHaveBeenCalledOnce()
    expect(update.mock.calls[0][0]).toBe(7)
    expect(update.mock.calls[0][1]).toHaveProperty('description', '')
  })

  it('sends trimmed description when updating on edit', async () => {
    const wrapper = await openWithDialogs('Old description')
    await wrapper.get('button[title="common.edit"]').trigger('click')
    await wrapper.get('input[placeholder="admin.errorPassthrough.form.descriptionPlaceholder"]').setValue('  New description  ')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(showError).not.toHaveBeenCalled()
    expect(update).toHaveBeenCalledOnce()
    expect(update.mock.calls[0][1]).toHaveProperty('description', 'New description')
  })

  it('still sends null for a blank description on create', async () => {
    const wrapper = await openWithDialogs()
    const createBtn = wrapper.findAll('button').find(b => b.text() === 'admin.errorPassthrough.createRule')
    expect(createBtn).toBeDefined()
    await createBtn!.trigger('click')
    await wrapper.get('input[placeholder="admin.errorPassthrough.form.namePlaceholder"]').setValue('New rule')
    await wrapper.get('[placeholder="admin.errorPassthrough.form.errorCodesPlaceholder"]').setValue('500')
    await wrapper.get('input[placeholder="admin.errorPassthrough.form.descriptionPlaceholder"]').setValue('   ')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(showError).not.toHaveBeenCalled()
    expect(create).toHaveBeenCalledOnce()
    expect(create.mock.calls[0][0]).toHaveProperty('description', null)
  })
})
