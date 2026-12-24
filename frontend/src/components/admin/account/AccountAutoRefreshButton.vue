<template>
  <UDropdownMenu
    :open="open"
    :items="menuItems"
    :content="{ align: 'end' }"
    :ui="{ content: 'w-56' }"
    @update:open="emit('update:open', $event)"
  >
    <UButton
      color="neutral"
      :variant="enabled ? 'soft' : 'outline'"
      icon="i-kubai-timer"
      :square="!enabled"
      :title="t('admin.accounts.autoRefresh')"
      :aria-label="t('admin.accounts.autoRefresh')"
      data-test="account-auto-refresh-trigger"
    >
      <span v-if="enabled" class="tabular-nums" data-test="account-auto-refresh-countdown">
        {{ t('admin.accounts.autoRefreshCountdown', { seconds: countdown }) }}
      </span>
    </UButton>
  </UDropdownMenu>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DropdownMenuItem } from '@nuxt/ui'

const props = defineProps<{
  enabled: boolean
  intervalSeconds: number
  intervals: readonly number[]
  open: boolean
  /**
   * Reactive getter invoked inside this child's own render effect so the 1s
   * countdown tick never invalidates AccountsView's root template.
   */
  getCountdown: () => number
}>()

const emit = defineEmits<{
  'update:open': [open: boolean]
  'update:enabled': [enabled: boolean]
  'update:interval': [seconds: number]
}>()

const { t } = useI18n()

const countdown = computed(() => props.getCountdown())

const keepMenuOpen = (event: Event) => event.preventDefault()

const intervalLabel = (sec: number) => {
  if (sec === 5) return t('admin.accounts.refreshInterval5s')
  if (sec === 10) return t('admin.accounts.refreshInterval10s')
  if (sec === 15) return t('admin.accounts.refreshInterval15s')
  if (sec === 30) return t('admin.accounts.refreshInterval30s')
  return `${sec}s`
}

const menuItems = computed<DropdownMenuItem[][]>(() => [
  [
    {
      type: 'checkbox',
      label: t('admin.accounts.enableAutoRefresh'),
      checked: props.enabled,
      onUpdateChecked: () => emit('update:enabled', !props.enabled),
      onSelect: keepMenuOpen
    }
  ],
  props.intervals.map((sec) => ({
    type: 'checkbox' as const,
    label: intervalLabel(sec),
    checked: props.intervalSeconds === sec,
    onUpdateChecked: () => emit('update:interval', sec),
    onSelect: keepMenuOpen
  }))
])
</script>
