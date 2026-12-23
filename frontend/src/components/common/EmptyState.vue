<template>
  <UEmpty
    variant="naked"
    data-slot="empty-state"
    :title="displayTitle"
    :description="description || undefined"
    :ui="{ root: 'gap-5 px-4 py-12 sm:p-12', header: 'gap-1.5', title: 'text-base', description: 'text-balance' }"
  >
    <template #leading>
      <div class="mb-2 flex size-12 items-center justify-center rounded-lg bg-elevated text-dimmed ring ring-default">
        <slot name="icon">
          <component v-if="icon && typeof icon !== 'string'" :is="icon" class="size-6" aria-hidden="true" />
          <UIcon
            v-else
            :name="typeof icon === 'string' && icon.startsWith('i-') ? icon : defaultIconName"
            class="size-6"
          />
        </slot>
      </div>
    </template>

    <!-- Action -->
    <template v-if="hasActions" #actions>
      <div class="flex flex-wrap items-center justify-center gap-2">
        <UButton
          v-if="showResetAction"
          color="neutral"
          variant="outline"
          size="md"
          icon="i-lucide-rotate-ccw"
          class="max-sm:min-h-11"
          :label="resolvedResetText"
          data-test="empty-state-reset"
          @click="$emit('reset')"
        />
        <slot name="action">
          <UButton
            v-if="actionText"
            color="primary"
            variant="solid"
            size="lg"
            class="max-sm:min-h-11"
            :to="actionTo"
            :icon="actionIcon ? 'i-lucide-plus' : undefined"
            :label="actionText"
            @click="!actionTo && $emit('action')"
          />
        </slot>
      </div>
    </template>
  </UEmpty>
</template>

<script setup lang="ts">
import { computed, useSlots } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Component } from 'vue'

const { t, te } = useI18n()
const slots = useSlots()

interface Props {
  icon?: Component | string
  title?: string
  description?: string
  actionText?: string
  actionTo?: string | object
  actionIcon?: boolean
  message?: string
  /** Empty-state kind: 'search' renders a search-empty icon and a "Clear filters" action button. */
  variant?: 'default' | 'search'
  /** Optional explicit label for the filter-reset button (shown when variant='search' or showReset=true). */
  resetText?: string
  showReset?: boolean
}

const props = withDefaults(defineProps<Props>(), {
  description: '',
  actionIcon: true,
  variant: 'default',
  resetText: '',
  showReset: false
})

const displayTitle = computed(() => props.title || props.message || t('common.noData'))
const defaultIconName = computed(() => (props.variant === 'search' ? 'i-lucide-search-x' : 'i-lucide-inbox'))
const showResetAction = computed(() => props.showReset || props.variant === 'search' || Boolean(props.resetText))
const resolvedResetText = computed(() => {
  if (props.resetText) return props.resetText
  return typeof te === 'function' && te('keys.clearFilters') ? t('keys.clearFilters') : t('common.reset')
})
const hasActions = computed(() => Boolean(props.actionText || slots.action || showResetAction.value))

defineEmits(['action', 'reset'])
</script>
