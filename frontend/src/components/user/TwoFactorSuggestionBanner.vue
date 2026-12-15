<template>
  <UBanner
    v-if="visible"
    color="info"
    icon="i-lucide-shield-check"
    :close="{
      color: 'neutral',
      variant: 'ghost',
      size: 'sm',
      title: t('twoFactorSuggestion.dismiss'),
      'aria-label': t('twoFactorSuggestion.dismiss'),
    }"
    data-test="two-factor-suggestion"
    :ui="{
      root: 'relative z-auto w-full rounded-xl border border-info/25 bg-info/[0.08] text-default dark:bg-info/[0.12]',
      container: 'max-w-none flex flex-wrap items-start justify-between gap-3 h-auto px-4 sm:px-4 lg:px-4 py-3 sm:flex-nowrap sm:items-center',
      left: 'hidden',
      center: 'flex min-w-0 flex-1 flex-wrap items-start gap-3 sm:flex-nowrap sm:items-center',
      icon: 'mt-0.5 size-5 shrink-0 text-info sm:mt-0',
      title: 'min-w-0 flex-1 whitespace-normal text-sm text-default',
      actions: 'flex shrink-0 items-center gap-2',
      right: 'flex shrink-0 items-center self-start sm:self-center',
      close: 'text-muted hover:text-highlighted',
    }"
    @close="dismiss"
  >
    <template #title>
      <p class="text-sm font-medium leading-snug text-highlighted text-pretty">
        {{ t('twoFactorSuggestion.title') }}
      </p>
      <p class="mt-0.5 text-xs leading-relaxed text-muted text-pretty">
        {{ t('twoFactorSuggestion.body') }}
      </p>
    </template>
    <template #actions>
      <UButton
        :to="{ name: 'Profile', query: { tab: 'security' } }"
        color="primary"
        variant="solid"
        size="sm"
        class="shrink-0"
      >
        {{ t('twoFactorSuggestion.enable') }}
      </UButton>
    </template>
  </UBanner>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { totpAPI } from '@/api'
import type { TotpStatus } from '@/types'

// 「建议开启 2FA」提示：只在全局功能已开启、当前用户未开启时出现，
// 可关闭（记住本页面的关闭状态），不强制、不阻塞任何操作。
const props = defineProps<{ storageKey: string }>()

const { t } = useI18n()
const status = ref<TotpStatus | null>(null)
const dismissed = ref(false)

const visible = computed(
  () => Boolean(status.value?.feature_enabled) && !status.value?.enabled && !dismissed.value,
)

const storageKey = computed(() => `totp-suggestion-dismissed:${props.storageKey}`)

const dismiss = () => {
  dismissed.value = true
  try {
    window.localStorage.setItem(storageKey.value, '1')
  } catch {
    // 隐私模式下 localStorage 可能不可写；本次会话内隐藏即可。
  }
}

onMounted(async () => {
  try {
    dismissed.value = window.localStorage.getItem(storageKey.value) === '1'
  } catch {
    dismissed.value = false
  }
  try {
    status.value = await totpAPI.getStatus()
  } catch {
    // 状态拿不到时保持静默：这是建议提示，不是安全门控。
    status.value = null
  }
})
</script>
