<template>
  <span
    :class="['inline-flex shrink-0', sizeClasses, colorClass]"
    :role="decorative ? undefined : 'status'"
    :aria-label="decorative ? undefined : t('common.loading')"
    :aria-hidden="decorative ? 'true' : undefined"
  >
    <UIcon name="i-kubai-loader-circle" class="size-full animate-spin motion-reduce:animate-none" aria-hidden="true" />
    <span v-if="!decorative" class="sr-only">{{ t('common.loading') }}</span>
  </span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

const { t } = useI18n()

type SpinnerSize = 'sm' | 'base' | 'md' | 'lg' | 'xl'
type SpinnerColor = 'primary' | 'secondary' | 'white' | 'gray' | 'current' | 'success'

interface Props {
  size?: SpinnerSize
  color?: SpinnerColor
  decorative?: boolean
}

const props = withDefaults(defineProps<Props>(), {
  size: 'md',
  color: 'primary',
  decorative: false
})

const sizeClasses = computed(() => {
  const sizes: Record<SpinnerSize, string> = {
    sm: 'size-4',
    base: 'size-5',
    md: 'size-8',
    lg: 'size-12',
    xl: 'size-16'
  }
  return sizes[props.size]
})

const colorClass = computed(() => {
  const colors: Record<SpinnerColor, string> = {
    primary: 'text-primary',
    secondary: 'text-muted',
    // On solid primary buttons; inverted follows the theme like the button label does.
    white: 'text-inverted',
    gray: 'text-dimmed',
    current: 'text-current',
    success: 'text-success'
  }
  return colors[props.color]
})
</script>
