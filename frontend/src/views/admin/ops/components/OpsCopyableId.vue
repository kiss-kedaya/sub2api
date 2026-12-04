<template>
  <button
    v-if="normalizedValue"
    type="button"
    :data-testid="testId"
    :data-full-id="normalizedValue"
    :data-copied="copied ? 'true' : 'false'"
    :title="tooltipText"
    :aria-label="ariaLabelText"
    :class="buttonClass"
    @click.stop="handleCopy"
    @keydown.enter.stop
    @keydown.space.stop
  >
    <span
      v-if="prefixBadge"
      class="shrink-0 rounded px-1 py-px font-sans text-[10px] font-semibold leading-tight tracking-wide"
      :class="prefixBadgeClass"
    >{{ prefixBadge }}</span>

    <span :class="textClass">{{ displayValue }}</span>

    <span
      v-if="variant === 'card'"
      class="mt-0.5 inline-flex min-w-[4.25rem] shrink-0 items-center justify-center gap-1 rounded-md px-1.5 py-0.5 font-sans text-[11px] font-semibold leading-none transition-colors duration-150"
      :class="cardActionClass"
    >
      <Icon :name="copied ? 'check' : 'copy'" size="xs" class="h-3 w-3 shrink-0" :stroke-width="2" />
      <span>{{ copied ? t('admin.ops.errorLog.copied') : t('admin.ops.errorLog.copy') }}</span>
    </span>
    <Icon
      v-else
      :name="copied ? 'check' : 'copy'"
      size="xs"
      class="shrink-0 transition-[color,opacity,transform] duration-150"
      :class="iconClass"
      :stroke-width="1.8"
    />
  </button>
  <span v-else :class="emptyClass">—</span>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import { useClipboard } from '@/composables/useClipboard'

interface Props {
  value?: string | null
  copiedMessage?: string
  titlePrefix?: string
  variant?: 'cell' | 'card' | 'inline'
  tone?: 'default' | 'upstream'
  prefixBadge?: string
  truncateMiddle?: boolean
  maxVisibleChars?: number
  headChars?: number
  tailChars?: number
  testId?: string
}

const props = withDefaults(defineProps<Props>(), {
  value: '',
  copiedMessage: '',
  titlePrefix: '',
  variant: 'cell',
  tone: 'default',
  prefixBadge: '',
  truncateMiddle: undefined,
  maxVisibleChars: 22,
  headChars: 10,
  tailChars: 8,
  testId: undefined
})

const { t } = useI18n()
const { copyToClipboard } = useClipboard()

const copied = ref(false)
let resetTimer: ReturnType<typeof setTimeout> | null = null

const normalizedValue = computed(() => String(props.value ?? '').trim())

const shouldTruncateMiddle = computed(() => {
  if (typeof props.truncateMiddle === 'boolean') return props.truncateMiddle
  return props.variant === 'cell'
})

const displayValue = computed(() => {
  const raw = normalizedValue.value
  if (!raw || !shouldTruncateMiddle.value) return raw
  const head = Math.max(1, props.headChars)
  const tail = Math.max(1, props.tailChars)
  const threshold = Math.max(props.maxVisibleChars, head + tail + 2)
  if (raw.length <= threshold) return raw
  return `${raw.slice(0, head)}…${raw.slice(-tail)}`
})

const tooltipText = computed(() => {
  const raw = normalizedValue.value
  if (!raw) return ''
  const action = copied.value ? t('admin.ops.errorLog.copied') : t('admin.ops.errorLog.clickToCopy')
  const head = props.titlePrefix ? `${props.titlePrefix}: ${raw}` : raw
  return `${head} · ${action}`
})

const ariaLabelText = computed(() => {
  const raw = normalizedValue.value
  if (!raw) return ''
  const action = copied.value ? t('admin.ops.errorLog.copied') : t('admin.ops.errorLog.clickToCopy')
  return props.titlePrefix ? `${props.titlePrefix} ${raw}, ${action}` : `${raw}, ${action}`
})

const toneClass = computed(() => {
  if (copied.value) {
    return 'border-emerald-300 bg-emerald-50 text-emerald-700 dark:border-emerald-500/40 dark:bg-emerald-500/15 dark:text-emerald-300'
  }
  if (props.tone === 'upstream') {
    return 'border-sky-200/90 bg-sky-50/75 text-sky-900 dark:border-sky-500/30 dark:bg-sky-500/10 dark:text-sky-200 [@media(hover:hover)_and_(pointer:fine)]:hover:border-sky-400/80 [@media(hover:hover)_and_(pointer:fine)]:hover:bg-sky-100/85 dark:[@media(hover:hover)_and_(pointer:fine)]:hover:border-sky-400/50 dark:[@media(hover:hover)_and_(pointer:fine)]:hover:bg-sky-500/20'
  }
  return 'border-gray-200/80 bg-gray-100/80 text-highlighted dark:border-dark-700/80 dark:bg-dark-800/80 [@media(hover:hover)_and_(pointer:fine)]:hover:border-primary/50 [@media(hover:hover)_and_(pointer:fine)]:hover:bg-primary/5 [@media(hover:hover)_and_(pointer:fine)]:hover:text-primary dark:[@media(hover:hover)_and_(pointer:fine)]:hover:border-primary/50 dark:[@media(hover:hover)_and_(pointer:fine)]:hover:bg-primary/10'
})

const buttonClass = computed(() => {
  const base =
    'group cursor-pointer font-mono tabular-nums text-left transition-[color,background-color,border-color,box-shadow,transform] duration-150 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary'
  if (props.variant === 'card') {
    return [
      base,
      'flex w-full max-w-full min-w-0 items-start justify-between gap-2.5 rounded-lg border px-2.5 py-2 text-sm font-medium active:scale-[0.99]',
      toneClass.value
    ]
  }
  if (props.variant === 'inline') {
    return [
      base,
      'inline-flex max-w-full min-w-0 min-h-7 items-center gap-1.5 rounded-lg border px-2 py-1 text-xs active:scale-[0.98]',
      toneClass.value
    ]
  }
  return [
    base,
    'inline-flex max-w-full min-w-0 min-h-8 sm:min-h-7 items-center gap-1.5 rounded-lg border px-2 py-1 text-xs select-none active:scale-[0.98]',
    toneClass.value
  ]
})

const textClass = computed(() => {
  if (props.variant === 'card') return 'min-w-0 flex-1 wrap-anywhere leading-snug'
  if (props.variant === 'inline') return 'min-w-0 wrap-anywhere leading-snug'
  return 'min-w-0 truncate leading-none'
})

const prefixBadgeClass = computed(() => {
  if (copied.value) {
    return 'bg-emerald-100 text-emerald-700 dark:bg-emerald-500/25 dark:text-emerald-200'
  }
  if (props.tone === 'upstream') {
    return 'bg-sky-100/90 text-sky-700 dark:bg-sky-500/25 dark:text-sky-200'
  }
  return 'bg-accented text-muted'
})

const cardActionClass = computed(() => {
  if (copied.value) {
    return 'bg-emerald-100 text-emerald-700 dark:bg-emerald-500/25 dark:text-emerald-200'
  }
  if (props.tone === 'upstream') {
    return 'bg-sky-100/80 text-sky-700 group-hover:bg-sky-200/80 dark:bg-sky-500/20 dark:text-sky-200 dark:group-hover:bg-sky-500/30'
  }
  return 'bg-default text-muted ring-1 ring-inset ring-default/80 group-hover:text-primary group-hover:ring-primary/35'
})

const iconClass = computed(() => {
  const size = props.variant === 'inline' ? 'h-3 w-3' : 'h-3.5 w-3.5'
  if (copied.value) {
    return `${size} text-emerald-600 dark:text-emerald-400 scale-105 opacity-100`
  }
  return `${size} opacity-60 group-hover:opacity-100`
})

const emptyClass = computed(() =>
  props.variant === 'inline' ? 'text-xs text-dimmed' : 'text-sm text-dimmed'
)

async function handleCopy() {
  const raw = normalizedValue.value
  if (!raw) return
  const msg = props.copiedMessage || t('admin.ops.errorLog.idCopied')
  const ok = await copyToClipboard(raw, msg)
  if (!ok) return
  copied.value = true
  if (resetTimer) clearTimeout(resetTimer)
  resetTimer = setTimeout(() => {
    copied.value = false
    resetTimer = null
  }, 1800)
}

onBeforeUnmount(() => {
  if (resetTimer) {
    clearTimeout(resetTimer)
    resetTimer = null
  }
})
</script>
