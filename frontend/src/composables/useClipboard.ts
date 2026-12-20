import { ref } from 'vue'
import { useAppStore } from '@/stores/app'
import { i18n } from '@/i18n'

/**
 * 检测是否为 iOS / iPadOS（包含 iPadOS 桌面 UA 伪装与微信/TG 等 WKWebView）
 */
export function isIOSLike(): boolean {
  if (typeof navigator === 'undefined') return false
  const ua = navigator.userAgent || ''
  if (/iP(hone|ad|od)/i.test(ua)) return true
  return navigator.platform === 'MacIntel' && Number(navigator.maxTouchPoints || 0) > 1
}

/**
 * 检测是否支持 Clipboard API（需要安全上下文：HTTPS/localhost）
 */
function isClipboardSupported(): boolean {
  return (
    typeof navigator !== 'undefined' &&
    typeof window !== 'undefined' &&
    typeof navigator.clipboard?.writeText === 'function' &&
    Boolean(window.isSecureContext)
  )
}

/**
 * 降级方案：使用 textarea + execCommand
 * 使用 textarea 而非 input，以正确处理多行文本；在弹窗打开时挂载到弹窗容器内，避免 focus-trap / inert 拦截；
 * 对 iOS Safari 额外使用 contentEditable + Range 选择以确保同步手势内复制成功。
 */
function fallbackCopy(text: string): boolean {
  if (typeof document === 'undefined') return false
  const activeEl = document.activeElement instanceof HTMLElement ? document.activeElement : null
  const container =
    (activeEl?.closest?.('[role="dialog"], .modal-overlay') as HTMLElement | null) ?? document.body
  if (!container) return false

  const selection = typeof window !== 'undefined' && typeof window.getSelection === 'function'
    ? window.getSelection()
    : null
  const savedRanges: Range[] = []
  if (selection && selection.rangeCount > 0) {
    for (let i = 0; i < selection.rangeCount; i += 1) {
      savedRanges.push(selection.getRangeAt(i).cloneRange())
    }
  }

  const textarea = document.createElement('textarea')
  textarea.value = text
  textarea.readOnly = false
  if (isIOSLike()) {
    textarea.contentEditable = 'true'
  }
  textarea.inputMode = 'none'
  textarea.setAttribute('aria-hidden', 'true')
  textarea.style.cssText =
    'position:fixed;left:-9999px;top:0;width:1px;height:1px;font-size:16px;opacity:0;pointer-events:none'
  container.appendChild(textarea)
  textarea.focus({ preventScroll: true })
  textarea.select()
  if (typeof textarea.setSelectionRange === 'function') {
    textarea.setSelectionRange(0, textarea.value.length)
  }
  if (isIOSLike() && selection && typeof document.createRange === 'function') {
    const range = document.createRange()
    range.selectNodeContents(textarea)
    selection.removeAllRanges()
    selection.addRange(range)
    if (typeof textarea.setSelectionRange === 'function') {
      textarea.setSelectionRange(0, 999999)
    }
  }
  try {
    return typeof document.execCommand === 'function' ? document.execCommand('copy') : false
  } catch {
    return false
  } finally {
    container.removeChild(textarea)
    if (selection) {
      selection.removeAllRanges()
      for (const range of savedRanges) {
        try {
          selection.addRange(range)
        } catch {
          // ignore detached selection ranges
        }
      }
    }
    activeEl?.focus?.({ preventScroll: true })
  }
}

/**
 * 纯函数复制入口（不依赖 Pinia / i18n 单例）：
 * - iOS / WKWebView 优先在点击同步手势内走 execCommand，防止 async Clipboard 失败后手势过期；
 * - 其他环境优先走 Clipboard API，失败后降级至 fallbackCopy。
 */
export async function writeClipboardText(text: string): Promise<boolean> {
  if (!text) return false

  if (isIOSLike()) {
    if (fallbackCopy(text)) return true
    if (isClipboardSupported()) {
      try {
        await navigator.clipboard.writeText(text)
        return true
      } catch {
        return false
      }
    }
    return false
  }

  if (isClipboardSupported()) {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      return fallbackCopy(text)
    }
  }
  return fallbackCopy(text)
}

export function useClipboard() {
  const { t } = i18n.global
  const appStore = useAppStore()
  const copied = ref(false)
  let resetTimer: ReturnType<typeof setTimeout> | null = null

  const copyToClipboard = async (
    text: string,
    successMessage?: string
  ): Promise<boolean> => {
    if (!text) return false

    const success = await writeClipboardText(text)

    if (success) {
      copied.value = true
      appStore.showSuccess(successMessage || t('common.copiedToClipboard'))
      if (resetTimer) clearTimeout(resetTimer)
      resetTimer = setTimeout(() => {
        copied.value = false
        resetTimer = null
      }, 2000)
    } else {
      appStore.showError(t('common.copyFailed'))
    }

    return success
  }

  return { copied, copyToClipboard }
}
