import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'

// Mock i18n
vi.mock('@/i18n', () => ({
  i18n: {
    global: {
      t: (key: string) => key,
    },
  },
}))

// Mock app store
const mockShowSuccess = vi.fn()
const mockShowError = vi.fn()

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess: mockShowSuccess,
    showError: mockShowError,
  }),
}))

import { isIOSLike, useClipboard, writeClipboardText } from '@/composables/useClipboard'

describe('useClipboard', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.useFakeTimers()
    vi.clearAllMocks()

    // 默认模拟安全上下文 + Clipboard API
    Object.defineProperty(window, 'isSecureContext', { value: true, writable: true })
    Object.defineProperty(navigator, 'clipboard', {
      value: {
        writeText: vi.fn().mockResolvedValue(undefined),
      },
      writable: true,
      configurable: true,
    })
  })

  afterEach(() => {
    vi.useRealTimers()
    // 恢复 execCommand
    if ('execCommand' in document) {
      delete (document as any).execCommand
    }
  })

  it('复制成功后 copied 变为 true', async () => {
    const { copied, copyToClipboard } = useClipboard()

    expect(copied.value).toBe(false)

    await copyToClipboard('hello')

    expect(copied.value).toBe(true)
  })

  it('copied 在 2 秒后自动恢复为 false', async () => {
    const { copied, copyToClipboard } = useClipboard()

    await copyToClipboard('hello')
    expect(copied.value).toBe(true)

    vi.advanceTimersByTime(2000)

    expect(copied.value).toBe(false)
  })

  it('复制成功时调用 showSuccess', async () => {
    const { copyToClipboard } = useClipboard()

    await copyToClipboard('hello', '已复制')

    expect(mockShowSuccess).toHaveBeenCalledWith('已复制')
  })

  it('无自定义消息时使用 i18n 默认消息', async () => {
    const { copyToClipboard } = useClipboard()

    await copyToClipboard('hello')

    expect(mockShowSuccess).toHaveBeenCalledWith('common.copiedToClipboard')
  })

  it('空文本返回 false 且不复制', async () => {
    const { copyToClipboard, copied } = useClipboard()

    const result = await copyToClipboard('')

    expect(result).toBe(false)
    expect(copied.value).toBe(false)
    expect(navigator.clipboard.writeText).not.toHaveBeenCalled()
  })

  it('Clipboard API 失败时降级到 fallback', async () => {
    const writeTextMock = navigator.clipboard.writeText as any
    writeTextMock.mockRejectedValue(new Error('API failed'))

    // jsdom 没有 execCommand，手动定义
    const documentAny = document as any
    documentAny.execCommand = vi.fn().mockReturnValue(true)

    const { copyToClipboard, copied } = useClipboard()
    const result = await copyToClipboard('fallback text')

    expect(result).toBe(true)
    expect(copied.value).toBe(true)
    expect(document.execCommand).toHaveBeenCalledWith('copy')
  })

  it('非安全上下文使用 fallback', async () => {
    Object.defineProperty(window, 'isSecureContext', { value: false, writable: true })

    const documentAny = document as any
    documentAny.execCommand = vi.fn().mockReturnValue(true)

    const { copyToClipboard, copied } = useClipboard()
    const result = await copyToClipboard('insecure context text')

    expect(result).toBe(true)
    expect(copied.value).toBe(true)
    expect(navigator.clipboard.writeText).not.toHaveBeenCalled()
    expect(document.execCommand).toHaveBeenCalledWith('copy')
  })

  it.each([false, true])('reports a thrown fallback error (secure context: %s)', async (secure) => {
    Object.defineProperty(window, 'isSecureContext', { value: secure, writable: true })
    vi.mocked(navigator.clipboard.writeText).mockRejectedValue(new Error('Clipboard denied'))
    Object.defineProperty(document, 'execCommand', {
      configurable: true,
      value: vi.fn(() => { throw new DOMException('Copy denied', 'NotAllowedError') })
    })
    const { copyToClipboard, copied } = useClipboard()
    await expect(copyToClipboard('text')).resolves.toBe(false)
    expect(copied.value).toBe(false)
    expect(mockShowError).toHaveBeenCalledWith('common.copyFailed')
    expect(mockShowSuccess).not.toHaveBeenCalled()
    expect(document.querySelector('textarea')).toBeNull()
  })

  it('所有复制方式均失败时调用 showError', async () => {
    const writeTextMock = navigator.clipboard.writeText as any
    writeTextMock.mockRejectedValue(new Error('fail'))

    const documentAny = document as any
    documentAny.execCommand = vi.fn().mockReturnValue(false)

    const { copyToClipboard, copied } = useClipboard()
    const result = await copyToClipboard('text')

    expect(result).toBe(false)
    expect(copied.value).toBe(false)
    expect(mockShowError).toHaveBeenCalled()
  })

  it('mounts fallback textarea inside active dialog without readonly and restores focus', async () => {
    Object.defineProperty(window, 'isSecureContext', { value: false, writable: true })

    const dialog = document.createElement('div')
    dialog.setAttribute('role', 'dialog')
    const btn = document.createElement('button')
    dialog.appendChild(btn)
    document.body.appendChild(dialog)
    btn.focus()

    let observedParent: HTMLElement | null = null
    let observedReadOnly: boolean | null = null
    ;(document as any).execCommand = vi.fn(() => {
      const ta = dialog.querySelector('textarea')
      observedParent = ta?.parentElement ?? null
      observedReadOnly = ta?.readOnly ?? null
      return true
    })

    const { copyToClipboard } = useClipboard()
    const result = await copyToClipboard('dialog-secret-123')

    expect(result).toBe(true)
    expect(observedParent).toBe(dialog)
    expect(observedReadOnly).toBe(false)
    expect(dialog.querySelector('textarea')).toBeNull()
    expect(document.activeElement).toBe(btn)
    dialog.remove()
  })

  it('prefers synchronous execCommand inside dialog on iOS and detects iPadOS desktop UA', async () => {
    const origUA = navigator.userAgent
    const origPlatform = navigator.platform
    const origTouchPoints = navigator.maxTouchPoints

    try {
      Object.defineProperty(navigator, 'userAgent', {
        configurable: true,
        value: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_2 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148 Safari/604.1',
      })
      expect(isIOSLike()).toBe(true)

      const writeTextMock = vi.mocked(navigator.clipboard.writeText)
      writeTextMock.mockRejectedValue(new Error('NotAllowedError'))

      let observedEditable: string | null = null
      let observedReadOnly: boolean | null = null
      ;(document as any).execCommand = vi.fn(() => {
        const ta = document.querySelector('textarea')
        observedEditable = ta?.contentEditable ?? null
        observedReadOnly = ta?.readOnly ?? null
        return true
      })

      await expect(writeClipboardText('0x11223344556677889900aabbccddeeff00112233')).resolves.toBe(true)
      expect(document.execCommand).toHaveBeenCalledWith('copy')
      expect(writeTextMock).not.toHaveBeenCalled()
      expect(observedReadOnly).toBe(false)
      expect(observedEditable).toBe('true')
      expect(document.querySelector('textarea')).toBeNull()

      // Fallback to navigator.clipboard.writeText if execCommand fails on iOS
      ;(document as any).execCommand = vi.fn().mockReturnValue(false)
      writeTextMock.mockResolvedValueOnce(undefined)
      await expect(writeClipboardText('ios-fallback-async')).resolves.toBe(true)
      expect(writeTextMock).toHaveBeenCalledWith('ios-fallback-async')

      // iPadOS desktop UA spoof detection
      Object.defineProperty(navigator, 'userAgent', {
        configurable: true,
        value: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Safari/605.1.15',
      })
      Object.defineProperty(navigator, 'platform', { configurable: true, value: 'MacIntel' })
      Object.defineProperty(navigator, 'maxTouchPoints', { configurable: true, value: 5 })
      expect(isIOSLike()).toBe(true)
    } finally {
      Object.defineProperty(navigator, 'userAgent', { configurable: true, value: origUA })
      Object.defineProperty(navigator, 'platform', { configurable: true, value: origPlatform })
      Object.defineProperty(navigator, 'maxTouchPoints', { configurable: true, value: origTouchPoints })
    }
  })
})
