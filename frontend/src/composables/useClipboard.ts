import { ref } from 'vue'
import { useAppStore } from '@/stores/app'
import { i18n } from '@/i18n'
import { isIOSLike, writeClipboardText } from '@/utils/clipboard'

export { isIOSLike, writeClipboardText }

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
