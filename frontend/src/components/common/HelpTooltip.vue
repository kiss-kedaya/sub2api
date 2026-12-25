<script lang="ts">
// Shared across every HelpTooltip on the page:
// 1. Only one help bubble stays open at a time (so touch users never stack two pinned bubbles).
// 2. A single module-level document click/keydown listener is attached ONLY while >=1 tooltip is
//    open (0 global listeners when closed, instead of 2 per mounted table-row tooltip).
interface ActiveTooltipEntry {
  close: () => void
  isInside: (target: Node) => boolean
  handlesDocumentDismiss: () => boolean
}

const activeTooltips = new Set<ActiveTooltipEntry>()
let documentListenersAttached = false

function handleSharedDocumentClick(event: MouseEvent) {
  const target = event.target as Node | null
  if (!target) return
  for (const entry of [...activeTooltips]) {
    if (!entry.handlesDocumentDismiss()) continue
    if (!entry.isInside(target)) entry.close()
  }
}

function handleSharedDocumentKeydown(event: KeyboardEvent) {
  if (event.key !== 'Escape') return
  for (const entry of [...activeTooltips]) {
    if (entry.handlesDocumentDismiss()) entry.close()
  }
}

function syncDocumentListeners() {
  if (typeof document === 'undefined') return
  const shouldAttach = activeTooltips.size > 0
  if (shouldAttach && !documentListenersAttached) {
    document.addEventListener('click', handleSharedDocumentClick, true)
    document.addEventListener('keydown', handleSharedDocumentKeydown)
    documentListenersAttached = true
  } else if (!shouldAttach && documentListenersAttached) {
    document.removeEventListener('click', handleSharedDocumentClick, true)
    document.removeEventListener('keydown', handleSharedDocumentKeydown)
    documentListenersAttached = false
  }
}

function registerActiveTooltip(entry: ActiveTooltipEntry) {
  activeTooltips.add(entry)
  syncDocumentListeners()
}

function unregisterActiveTooltip(entry: ActiveTooltipEntry) {
  if (activeTooltips.delete(entry)) {
    syncDocumentListeners()
  }
}

function closeOtherActiveTooltips(self: ActiveTooltipEntry) {
  for (const entry of [...activeTooltips]) {
    if (entry !== self) entry.close()
  }
}
</script>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, useTemplateRef } from 'vue'
import { useI18n } from 'vue-i18n'

function tryUseI18nT(): ((key: string) => string) | null {
  try {
    return useI18n().t
  } catch {
    return null
  }
}

const safeT = tryUseI18nT()

// trigger:
// - 'auto' (default): hover opens (with open/close buffer), tap/click pins it open, keyboard focus opens,
//   Escape / outside click / blur closes. Keeps every tooltip reachable on touch & keyboard.
// - 'hover': mouse enter / leave only.
// - 'click': click toggles, outside click / Escape closes.
const props = withDefaults(defineProps<{
  content?: string
  trigger?: 'hover' | 'click' | 'auto'
  side?: 'top' | 'bottom' | 'left' | 'right'
  widthClass?: string
  ariaLabel?: string
  openDelay?: number
  closeDelay?: number
}>(), {
  trigger: 'auto',
  side: 'top',
  widthClass: 'w-64',
  ariaLabel: undefined,
  openDelay: 300,
  closeDelay: 200,
})

const closeLabel = computed(() => (safeT ? safeT('common.close') : 'Close'))
const triggerAriaLabel = computed(() => props.ariaLabel || (safeT ? safeT('common.info') : 'Info'))

const show = ref(false)
// Lazy-mount <UPopover> on first interaction so table rows with multiple HelpTooltips only
// render a lightweight trigger button until actually hovered/focused/clicked.
const popoverMounted = ref(false)
// 'auto' only: true once the user tapped / clicked / pressed the trigger, so moving the pointer away keeps it
// open. That is what makes the bubble usable on touch, where there is no hover to hold it.
const pinned = ref(false)
const triggerRef = useTemplateRef<HTMLElement>('trigger')
const tooltipRef = useTemplateRef<HTMLElement>('tooltip')

let openTimer: ReturnType<typeof setTimeout> | null = null
let closeTimer: ReturnType<typeof setTimeout> | null = null
let pointerDrivenEnter = false
let pointerDrivenLeave = false

function clearOpenTimer() {
  if (openTimer !== null) {
    clearTimeout(openTimer)
    openTimer = null
  }
}

function clearCloseTimer() {
  if (closeTimer !== null) {
    clearTimeout(closeTimer)
    closeTimer = null
  }
}

function clearTimers() {
  clearOpenTimer()
  clearCloseTimer()
}

const tooltipEntry: ActiveTooltipEntry = {
  close: closeTooltip,
  isInside: (target: Node) => Boolean(triggerRef.value?.contains(target) || tooltipRef.value?.contains(target)),
  handlesDocumentDismiss: () => props.trigger !== 'hover' && show.value,
}

function openTooltip() {
  clearCloseTimer()
  if (!popoverMounted.value) popoverMounted.value = true
  show.value = true
  registerActiveTooltip(tooltipEntry)
}

function closeTooltip() {
  clearTimers()
  show.value = false
  pinned.value = false
  unregisterActiveTooltip(tooltipEntry)
}

// 'auto' opens are exclusive: another bubble closing is not a reason for this one to stay open.
function openAutoTooltip() {
  closeOtherActiveTooltips(tooltipEntry)
  openTooltip()
}

function openForTrigger() {
  if (props.trigger === 'auto') {
    openAutoTooltip()
  } else {
    openTooltip()
  }
}

function isInside(container: HTMLElement | null, target: EventTarget | null): boolean {
  return target instanceof Node && !!container?.contains(target)
}

function scheduleHoverOpen() {
  clearCloseTimer()
  if (show.value) return
  clearOpenTimer()
  if (props.openDelay <= 0) {
    openForTrigger()
    return
  }
  openTimer = setTimeout(() => {
    openTimer = null
    openForTrigger()
  }, props.openDelay)
}

function scheduleHoverClose() {
  clearOpenTimer()
  if (!show.value) return
  clearCloseTimer()
  if (props.closeDelay <= 0) {
    closeTooltip()
    return
  }
  closeTimer = setTimeout(() => {
    closeTimer = null
    if (props.trigger === 'auto' && pinned.value) return
    closeTooltip()
  }, props.closeDelay)
}

function onTriggerPointerEnter(event: PointerEvent) {
  if (props.trigger === 'click' || event.pointerType !== 'mouse') return
  pointerDrivenEnter = true
  scheduleHoverOpen()
}

function onTriggerPointerLeave(event: PointerEvent) {
  if (props.trigger === 'click' || event.pointerType !== 'mouse') return
  pointerDrivenLeave = true
  clearOpenTimer()
  if (props.trigger === 'auto' && pinned.value) return
  if (isInside(tooltipRef.value, event.relatedTarget)) return
  scheduleHoverClose()
}

function onTooltipPointerEnter() {
  clearCloseTimer()
}

function onTooltipPointerLeave(event: PointerEvent) {
  if (props.trigger === 'click' || event.pointerType !== 'mouse') return
  pointerDrivenLeave = true
  if (props.trigger === 'auto' && pinned.value) return
  if (isInside(triggerRef.value, event.relatedTarget)) return
  scheduleHoverClose()
}

function onEnter() {
  if (props.trigger !== 'hover') return
  openTooltip()
}

// 悬停模式下指针在触发图标与提示框之间往返时保持打开，便于选中提示里的文字。
function onLeave(event: MouseEvent) {
  if (props.trigger !== 'hover') return
  if (isInside(tooltipRef.value, event.relatedTarget)) return
  closeTooltip()
}

function onTriggerEnter() {
  if (pointerDrivenEnter) {
    pointerDrivenEnter = false
    return
  }
  if (props.trigger === 'auto') {
    // Touch also emits an emulated mouse enter right before the click that follows it; opening here is what
    // makes the tap feel immediate, and the click then pins it.
    openAutoTooltip()
    return
  }
  onEnter()
}

function onTriggerLeave(event: MouseEvent) {
  if (pointerDrivenLeave) {
    pointerDrivenLeave = false
    return
  }
  clearOpenTimer()
  if (props.trigger === 'auto') {
    if (pinned.value || isInside(tooltipRef.value, event.relatedTarget)) return
    closeTooltip()
    return
  }
  onLeave(event)
}

function onTooltipLeave(event: MouseEvent) {
  if (pointerDrivenLeave) {
    pointerDrivenLeave = false
    return
  }
  if (props.trigger === 'click') return
  if (props.trigger === 'auto' && pinned.value) return
  if (isInside(triggerRef.value, event.relatedTarget)) return
  closeTooltip()
}

function onFocusIn() {
  if (props.trigger !== 'auto') return
  openAutoTooltip()
}

function onFocusOut(event: FocusEvent) {
  if (props.trigger !== 'auto') return
  if (isInside(triggerRef.value, event.relatedTarget) || isInside(tooltipRef.value, event.relatedTarget)) return
  closeTooltip()
}

function onClick(event: MouseEvent) {
  if (props.trigger === 'hover') return
  event.stopPropagation()
  if (props.trigger === 'auto') {
    // Already open from hover or focus: the click pins it, a second click closes it.
    if (show.value && !pinned.value) {
      pinned.value = true
      return
    }
    if (show.value) {
      closeTooltip()
      return
    }
    openAutoTooltip()
    pinned.value = true
    return
  }
  if (show.value) {
    closeTooltip()
    return
  }
  openTooltip()
}

// The popover closes itself on outside pointerdown / Escape; the trigger toggles on its own click.
function onOpenChange(open: boolean) {
  if (!open) closeTooltip()
}

const popoverContent = computed(() => ({
  side: props.side,
  align: 'center' as const,
  sideOffset: 8,
  // Keeps the bubble inside the viewport on a 390px phone instead of running off the edge.
  collisionPadding: 8,
  // A help bubble must not steal focus from the field the user is typing in.
  onOpenAutoFocus: (event: Event) => event.preventDefault(),
  onCloseAutoFocus: (event: Event) => event.preventDefault(),
  onPointerDownOutside: (event: CustomEvent<{ originalEvent: PointerEvent }>) => {
    if (isInside(triggerRef.value, event.detail?.originalEvent?.target ?? null)) event.preventDefault()
  },
  // The bubble is rendered outside the trigger, so while the trigger holds keyboard focus the
  // popover sees that focus as "outside" and closes itself the moment it opens. Focus on our
  // own trigger is what opened it; only focus that goes somewhere else should dismiss.
  // jsdom does not raise this event, so HintFormField.spec.ts cannot cover it: it was found and
  // checked in a real browser (Tab onto the icon, the bubble must still be there 500ms later).
  onFocusOutside: (event: CustomEvent<{ originalEvent: FocusEvent }>) => {
    if (isInside(triggerRef.value, event.detail?.originalEvent?.target ?? null)) event.preventDefault()
  },
}))

onBeforeUnmount(() => {
  clearTimers()
  unregisterActiveTooltip(tooltipEntry)
})
</script>

<template>
  <div
    ref="trigger"
    class="group relative ml-1 inline-flex items-center align-middle"
    @pointerenter="onTriggerPointerEnter"
    @pointerleave="onTriggerPointerLeave"
    @mouseenter="onTriggerEnter"
    @mouseleave="onTriggerLeave"
    @focusin="onFocusIn"
    @focusout="onFocusOut"
    @click="onClick"
  >
    <span class="inline-flex items-center">
      <!-- Trigger Icon -->
      <slot name="trigger">
        <button
          v-if="props.trigger === 'auto' || props.trigger === 'click'"
          type="button"
          :data-hint-trigger="props.trigger === 'auto' ? '' : undefined"
          class="relative inline-flex size-5 cursor-help items-center justify-center rounded-full text-dimmed transition-colors hover:text-highlighted focus-visible:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary max-sm:after:absolute max-sm:after:-inset-3 max-sm:after:content-[''] [@media(pointer:coarse)]:after:absolute [@media(pointer:coarse)]:after:-inset-3 [@media(pointer:coarse)]:after:content-['']"
          :aria-label="triggerAriaLabel"
          :aria-expanded="show"
        >
          <UIcon name="i-kubai-info" class="size-4" />
        </button>
        <UIcon
          v-else
          name="i-kubai-info"
          class="size-4 cursor-help text-dimmed transition-colors hover:text-highlighted"
        />
      </slot>
    </span>

    <UPopover
      v-if="popoverMounted"
      :open="show"
      :reference="triggerRef ?? undefined"
      :content="popoverContent"
      :ui="{ content: 'z-[90] max-w-[calc(100vw-1rem)]' }"
      @update:open="onOpenChange"
    >
      <template #content>
        <!-- before/after: 双向延伸透明桥接，覆盖上下任意翻转方向下触发器与浮层间的空隙。 -->
        <div
          ref="tooltip"
          role="tooltip"
          :class="[
            'relative max-w-full select-text p-3 text-xs leading-relaxed text-default before:absolute before:inset-x-0 before:top-full before:h-3 after:absolute after:inset-x-0 after:bottom-full after:h-3',
            props.trigger === 'click' && 'pr-8',
            props.widthClass,
          ]"
          @pointerenter="onTooltipPointerEnter"
          @pointerleave="onTooltipPointerLeave"
          @mouseenter="onTooltipPointerEnter"
          @mouseleave="onTooltipLeave"
        >
          <UButton
            v-if="props.trigger === 'click'"
            icon="i-kubai-x"
            color="neutral"
            variant="ghost"
            size="xs"
            class="absolute right-1 top-1 [@media(pointer:coarse)]:after:absolute [@media(pointer:coarse)]:after:-inset-2.5 [@media(pointer:coarse)]:after:content-['']"
            :aria-label="closeLabel"
            @click.stop="closeTooltip"
          />
          <div class="max-h-[min(50dvh,20rem)] overflow-y-auto">
            <slot><slot name="content">{{ content }}</slot></slot>
          </div>
        </div>
      </template>
    </UPopover>
  </div>
</template>
