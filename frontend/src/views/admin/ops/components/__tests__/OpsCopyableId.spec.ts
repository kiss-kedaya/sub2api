import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import OpsCopyableId from '../OpsCopyableId.vue'

const copyToClipboardMock = vi.fn()

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copied: { value: false },
    copyToClipboard: copyToClipboardMock
  })
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key })
  }
})

describe('OpsCopyableId', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    copyToClipboardMock.mockReset()
    copyToClipboardMock.mockResolvedValue(true)
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('middle-truncates long IDs in cell variant while copying full verbatim value', async () => {
    const fullId = '202612040343110636313488268d9d6hBPJEqUy'
    const wrapper = mount(OpsCopyableId, {
      props: {
        value: fullId,
        tone: 'upstream',
        titlePrefix: 'Upstream ID',
        copiedMessage: 'Upstream ID copied',
        testId: 'copy-upstream-id'
      }
    })

    const btn = wrapper.get('[data-testid="copy-upstream-id"]')
    expect(btn.text()).toBe('2026120403…hBPJEqUy')
    expect(btn.attributes('data-full-id')).toBe(fullId)
    expect(btn.attributes('title')).toContain(fullId)

    await btn.trigger('click')
    await flushPromises()

    expect(copyToClipboardMock).toHaveBeenCalledWith(fullId, 'Upstream ID copied')
    expect(btn.attributes('data-copied')).toBe('true')

    vi.advanceTimersByTime(1800)
    await flushPromises()
    expect(btn.attributes('data-copied')).toBe('false')
    wrapper.unmount()
  })

  it('shows full unbroken ID in card variant and keeps copied=false when clipboard fails', async () => {
    copyToClipboardMock.mockResolvedValueOnce(false)
    const fullId = '550e8400-e29b-41d4-a716-446655440000'
    const wrapper = mount(OpsCopyableId, {
      props: {
        value: fullId,
        variant: 'card',
        testId: 'copy-card-id'
      }
    })

    const btn = wrapper.get('[data-testid="copy-card-id"]')
    expect(btn.text()).toContain(fullId)
    expect(btn.text()).not.toContain('…')

    await btn.trigger('click')
    await flushPromises()

    expect(copyToClipboardMock).toHaveBeenCalledWith(fullId, 'admin.ops.errorLog.idCopied')
    expect(btn.attributes('data-copied')).toBe('false')
    wrapper.unmount()
  })

  it('stops click propagation so parent clickable rows do not open detail modals', async () => {
    const onParentClick = vi.fn()
    const wrapper = mount({
      components: { OpsCopyableId },
      template: `
        <div data-testid="row" @click="onParentClick">
          <OpsCopyableId value="req-stop-123" test-id="copy-id" />
        </div>
      `,
      setup() {
        return { onParentClick }
      }
    })

    await wrapper.get('[data-testid="copy-id"]').trigger('click')
    await flushPromises()

    expect(copyToClipboardMock).toHaveBeenCalledWith('req-stop-123', 'admin.ops.errorLog.idCopied')
    expect(onParentClick).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('renders an em dash placeholder without a button when empty', () => {
    const wrapper = mount(OpsCopyableId, { props: { value: '   ' } })
    expect(wrapper.find('button').exists()).toBe(false)
    expect(wrapper.text()).toBe('—')
    wrapper.unmount()
  })

  it('applies Light/Dark contrast borders, mobile min-w-0 truncation, and inline copy interaction', async () => {
    const defaultWrapper = mount(OpsCopyableId, {
      props: {
        value: 'INV202612040002DEMO',
        variant: 'inline',
        prefixBadge: 'NO',
        testId: 'inline-copy-id'
      }
    })

    const defaultBtn = defaultWrapper.get('[data-testid="inline-copy-id"]')
    const defaultClasses = defaultBtn.classes()
    expect(defaultClasses).toContain('max-w-full')
    expect(defaultClasses).toContain('min-w-0')
    expect(defaultClasses).toContain('min-h-7')
    expect(defaultClasses).toContain('rounded-lg')
    expect(defaultClasses).toContain('border-gray-200/80')
    expect(defaultClasses).toContain('dark:border-dark-700/80')
    expect(defaultClasses).toContain('bg-gray-100/80')
    expect(defaultClasses).toContain('dark:bg-dark-800/80')

    const textSpan = defaultBtn.findAll('span').find((s) => s.text() === 'INV202612040002DEMO')
    expect(textSpan).toBeDefined()
    expect(textSpan!.classes()).toContain('min-w-0')
    expect(textSpan!.classes()).toContain('wrap-anywhere')

    await defaultBtn.trigger('click')
    await flushPromises()
    expect(copyToClipboardMock).toHaveBeenCalledWith('INV202612040002DEMO', 'admin.ops.errorLog.idCopied')
    expect(defaultBtn.classes()).toContain('border-emerald-300')
    expect(defaultBtn.classes()).toContain('dark:border-emerald-500/40')
    defaultWrapper.unmount()

    const upstreamWrapper = mount(OpsCopyableId, {
      props: {
        value: 'up_long_id_0123456789abcdef',
        tone: 'upstream',
        variant: 'cell',
        testId: 'cell-upstream-id'
      }
    })
    const upBtn = upstreamWrapper.get('[data-testid="cell-upstream-id"]')
    expect(upBtn.classes()).toContain('border-sky-200/90')
    expect(upBtn.classes()).toContain('dark:border-sky-500/30')
    expect(upBtn.classes()).toContain('max-w-full')
    expect(upBtn.classes()).toContain('min-w-0')
    const upTextSpan = upBtn.findAll('span').find((s) => s.text().includes('…'))
    expect(upTextSpan).toBeDefined()
    expect(upTextSpan!.classes()).toContain('truncate')
    upstreamWrapper.unmount()
  })
})
