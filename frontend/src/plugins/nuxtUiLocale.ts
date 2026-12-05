import { computed, shallowRef, watch } from 'vue'
import type { Locale, Messages } from '@nuxt/ui'
import en from '@nuxt/ui/runtime/locale/en.js'
import { i18n } from '@/i18n'

type NuxtUiLocale = Locale<Messages>

const zhLocaleRef = shallowRef<NuxtUiLocale | null>(null)
let zhLocalePromise: Promise<void> | null = null

function ensureZhLocale(): void {
  if (zhLocaleRef.value || zhLocalePromise) return
  zhLocalePromise = import('@nuxt/ui/runtime/locale/zh_cn.js')
    .then((mod) => {
      zhLocaleRef.value = mod.default as NuxtUiLocale
    })
    .catch(() => {
      zhLocalePromise = null
    })
}

/** Called inside setup so the computed belongs to this SSR application. */
export function useNuxtUiLocale() {
  watch(
    () => i18n.global.locale.value,
    (locale) => {
      if (locale === 'zh') {
        ensureZhLocale()
      }
    },
    { immediate: true },
  )

  return computed<NuxtUiLocale>(() =>
    i18n.global.locale.value === 'zh' && zhLocaleRef.value ? zhLocaleRef.value : en,
  )
}
