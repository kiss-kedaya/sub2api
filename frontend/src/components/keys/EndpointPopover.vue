<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useClipboard } from '@/composables/useClipboard'
import type { CustomEndpoint } from '@/types'

const props = defineProps<{
  apiBaseUrl: string
  customEndpoints: CustomEndpoint[]
}>()

const { t } = useI18n()
const { copyToClipboard } = useClipboard()
const copiedEndpoint = ref<string | null>(null)
const activeIndex = ref<number | null>(null)

const HOVER_OPEN_DELAY_MS = 300
const HOVER_CLOSE_DELAY_MS = 200
const POPOVER_CONTENT_OPTIONS = {
  side: 'top' as const,
  align: 'center' as const,
  sideOffset: 8,
  collisionPadding: { top: 76, right: 16, bottom: 16, left: 16 },
}

let copiedResetTimer: number | undefined
let openTimer: number | undefined
let closeTimer: number | undefined

const allEndpoints = computed(() => {
  const items: Array<{ name: string; endpoint: string; description: string; isDefault: boolean }> = []
  if (props.apiBaseUrl) {
    items.push({
      name: t('keys.endpoints.title'),
      endpoint: props.apiBaseUrl,
      description: '',
      isDefault: true,
    })
  }
  for (const ep of props.customEndpoints) {
    items.push({ ...ep, isDefault: false })
  }
  return items
})

function clearHoverTimers() {
  if (openTimer !== undefined) {
    window.clearTimeout(openTimer)
    openTimer = undefined
  }
  if (closeTimer !== undefined) {
    window.clearTimeout(closeTimer)
    closeTimer = undefined
  }
}

function isFineHoverDevice(): boolean {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return true
  return window.matchMedia('(hover: hover) and (pointer: fine)').matches
}

function openTooltipNow(index: number) {
  clearHoverTimers()
  activeIndex.value = index
}

function scheduleOpenTooltip(index: number) {
  if (!isFineHoverDevice()) return
  if (closeTimer !== undefined) {
    window.clearTimeout(closeTimer)
    closeTimer = undefined
  }
  if (activeIndex.value === index) return
  if (openTimer !== undefined) {
    window.clearTimeout(openTimer)
  }
  const delay = activeIndex.value !== null ? 0 : HOVER_OPEN_DELAY_MS
  if (delay === 0) {
    activeIndex.value = index
    return
  }
  openTimer = window.setTimeout(() => {
    openTimer = undefined
    activeIndex.value = index
  }, delay)
}

function scheduleCloseTooltip(index: number) {
  if (openTimer !== undefined) {
    window.clearTimeout(openTimer)
    openTimer = undefined
  }
  if (activeIndex.value !== index) return
  if (closeTimer !== undefined) {
    window.clearTimeout(closeTimer)
  }
  closeTimer = window.setTimeout(() => {
    closeTimer = undefined
    if (activeIndex.value === index) {
      activeIndex.value = null
    }
  }, HOVER_CLOSE_DELAY_MS)
}

function cancelScheduledClose() {
  if (closeTimer !== undefined) {
    window.clearTimeout(closeTimer)
    closeTimer = undefined
  }
}

function closeTooltipNow(index: number) {
  clearHoverTimers()
  if (activeIndex.value === index) {
    activeIndex.value = null
  }
}

function toggleTooltip(index: number) {
  clearHoverTimers()
  activeIndex.value = activeIndex.value === index ? null : index
}

function onPopoverOpenChange(index: number, nextOpen: boolean) {
  clearHoverTimers()
  if (nextOpen) {
    activeIndex.value = index
  } else if (activeIndex.value === index) {
    activeIndex.value = null
  }
}

function onTriggerFocusOut(index: number, event: FocusEvent) {
  const related = event.relatedTarget as Node | null
  const current = event.currentTarget as HTMLElement | null
  if (related && current?.contains(related)) return
  scheduleCloseTooltip(index)
}

async function copy(url: string) {
  const success = await copyToClipboard(url, t('keys.endpoints.copied'))
  if (!success) return

  copiedEndpoint.value = url
  if (copiedResetTimer !== undefined) {
    window.clearTimeout(copiedResetTimer)
  }
  copiedResetTimer = window.setTimeout(() => {
    if (copiedEndpoint.value === url) {
      copiedEndpoint.value = null
    }
  }, 1800)
}

function tooltipHint(endpoint: string): string {
  return copiedEndpoint.value === endpoint
    ? t('keys.endpoints.copiedHint')
    : t('keys.endpoints.clickToCopy')
}

function speedTestUrl(endpoint: string): string {
  return `https://www.tcptest.cn/http/${encodeURIComponent(endpoint)}`
}

onBeforeUnmount(() => {
  if (copiedResetTimer !== undefined) {
    window.clearTimeout(copiedResetTimer)
  }
  clearHoverTimers()
})
</script>

<template>
  <div v-if="allEndpoints.length > 0" class="flex min-w-0 max-w-full flex-wrap gap-2">
    <div
      v-for="(item, index) in allEndpoints"
      :key="index"
      class="flex min-h-11 w-full min-w-0 max-w-full items-center gap-2 rounded-xl border border-default bg-default pl-3 pr-1 text-xs shadow-xs transition-colors sm:min-h-10 sm:w-auto [@media(hover:hover)_and_(pointer:fine)]:hover:border-accented"
    >
      <div class="flex min-w-0 max-w-[35%] shrink-0 items-center gap-1.5">
        <span class="truncate font-medium text-toned" :title="item.name">{{ item.name }}</span>
        <span
          v-if="item.isDefault"
          class="hidden shrink-0 rounded-sm bg-primary/10 px-1 py-px text-[10px] font-medium leading-tight text-primary sm:inline"
        >{{ t('keys.endpoints.default') }}</span>
      </div>

      <span class="h-3.5 w-px bg-accented" aria-hidden="true" />

      <UPopover
        :open="activeIndex === index"
        :content="POPOVER_CONTENT_OPTIONS"
        :ui="{ content: 'z-50 max-w-[min(24rem,calc(100vw-32px))] p-0' }"
        arrow
        @update:open="onPopoverOpenChange(index, $event)"
      >
        <div
          class="relative flex min-w-0 flex-1 items-center gap-1 sm:max-w-sm"
          data-test="endpoint-trigger"
          @keydown.esc.stop="closeTooltipNow(index)"
          @mouseenter="scheduleOpenTooltip(index)"
          @mouseleave="scheduleCloseTooltip(index)"
          @focusin="openTooltipNow(index)"
          @focusout="onTriggerFocusOut(index, $event)"
        >
          <code
            class="min-w-0 flex-1 cursor-pointer truncate rounded-xs py-2 font-mono text-default decoration-muted/60 decoration-dashed underline-offset-2 focus:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary sm:flex-initial [@media(hover:hover)_and_(pointer:fine)]:hover:text-primary [@media(hover:hover)_and_(pointer:fine)]:hover:underline"
            role="button"
            tabindex="0"
            @click.stop="copy(item.endpoint)"
            @keydown.enter.prevent="copy(item.endpoint)"
            @keydown.space.prevent="copy(item.endpoint)"
          >{{ item.endpoint }}</code>

          <div class="ml-auto flex shrink-0 items-center">
            <button
              v-if="item.description"
              type="button"
              data-test="endpoint-info-toggle"
              class="inline-flex size-11 items-center justify-center rounded-lg text-dimmed transition-colors hover:bg-elevated focus-visible:outline-2 focus-visible:outline-primary sm:size-8 [@media(hover:hover)_and_(pointer:fine)]:hover:text-highlighted"
              :aria-label="item.name"
              :aria-expanded="activeIndex === index"
              @click.stop="toggleTooltip(index)"
            >
              <UIcon name="i-lucide-info" class="size-3.5 sm:size-3" aria-hidden="true" />
            </button>
            <button
              type="button"
              class="inline-flex size-11 items-center justify-center rounded-lg transition-colors hover:bg-elevated focus-visible:outline-2 focus-visible:outline-primary sm:size-8"
              :class="copiedEndpoint === item.endpoint
                ? 'bg-success/10 text-success'
                : 'text-dimmed [@media(hover:hover)_and_(pointer:fine)]:hover:text-highlighted'"
              :aria-label="tooltipHint(item.endpoint)"
              @click.stop="copy(item.endpoint)"
            >
              <svg v-if="copiedEndpoint === item.endpoint" class="h-3.5 w-3.5 sm:h-3 sm:w-3" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2.2">
                <path stroke-linecap="round" stroke-linejoin="round" d="M5 13l4 4L19 7" />
              </svg>
              <svg v-else class="h-3.5 w-3.5 sm:h-3 sm:w-3" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
                <path stroke-linecap="round" stroke-linejoin="round" d="M8 16H6a2 2 0 01-2-2V6a2 2 0 012-2h8a2 2 0 012 2v2m-6 12h8a2 2 0 002-2v-8a2 2 0 00-2-2h-8a2 2 0 00-2 2v8a2 2 0 002 2z" />
              </svg>
            </button>

            <a
              :href="speedTestUrl(item.endpoint)"
              target="_blank"
              rel="noopener noreferrer"
              class="inline-flex size-11 items-center justify-center rounded-lg text-muted transition-colors hover:bg-elevated focus-visible:outline-2 focus-visible:outline-primary sm:size-8 [@media(hover:hover)_and_(pointer:fine)]:hover:text-warning"
              :aria-label="t('keys.endpoints.speedTest')"
              :title="t('keys.endpoints.speedTest')"
              @click.stop
            >
              <svg class="h-3.5 w-3.5 sm:h-3 sm:w-3" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
                <path stroke-linecap="round" stroke-linejoin="round" d="M13 10V3L4 14h7v7l9-11h-7z" />
              </svg>
            </a>
          </div>
        </div>

        <template #content>
          <div
            role="tooltip"
            data-test="endpoint-popover-tooltip"
            class="px-3 py-2.5 text-left"
            @mouseenter="cancelScheduledClose"
            @mouseleave="scheduleCloseTooltip(index)"
          >
            <p class="max-w-[22rem] wrap-anywhere font-mono text-xs leading-5 text-highlighted">{{ item.endpoint }}</p>
            <p
              v-if="item.description"
              class="mt-0.5 max-w-[22rem] wrap-anywhere text-xs leading-5 text-toned"
            >
              {{ item.description }}
            </p>
            <p
              class="flex items-center gap-1.5 text-[11px] leading-4 text-primary"
              :class="item.description ? 'mt-1.5' : 'mt-1'"
            >
              <span class="h-1.5 w-1.5 rounded-full bg-primary"></span>
              {{ tooltipHint(item.endpoint) }}
            </p>
          </div>
        </template>
      </UPopover>
    </div>
  </div>
</template>
