<template>
  <BaseDialogPortal>
    <!-- The veil and stacking layer. It keeps the `modal-overlay` class: the console theme scopes
         its colour variables to `body > .modal-overlay`, and dialog content relies on them.
         It stays mounted until the panel's closing animation has finished. -->
    <div
      v-if="rendered"
      ref="overlayRef"
      class="modal-overlay base-dialog"
      :data-state="show ? 'open' : 'closed'"
      :data-mobile-variant="mobileVariant"
      :data-scrolled="bodyScrolled ? 'true' : undefined"
      :data-dragging="sheetDragY > 0 ? 'true' : undefined"
      :style="[zIndexStyle, viewportStyle, sheetDragStyle]"
      :aria-hidden="!isTopmost || undefined"
      :inert="!isTopmost || undefined"
      @click.self="handleClose"
    >
      <!-- Nuxt UI modal rendered in place: the layer above owns stacking, Escape and outside
           clicks, so legacy popups teleported to <body> stay usable while a dialog is open. -->
      <UModal
        :open="show"
        :title="title"
        :description="description"
        :portal="false"
        :overlay="false"
        :modal="false"
        :dismissible="false"
        :close="showCloseButton ? closeButtonProps : false"
        :content="contentProps"
        :ui="modalUi"
        @after:leave="onPanelLeft"
      >
        <template #title>
          <span class="inline-flex min-w-0 items-center gap-1">
            <span :id="dialogId" class="min-w-0">{{ title }}</span>
            <HelpTooltip
              v-if="help"
              trigger="auto"
              side="bottom"
              :content="help"
              :width-class="helpWidthClass"
              :aria-label="title"
            />
            <slot name="title-extra"></slot>
          </span>
        </template>
        <template v-if="$slots.description" #description>
          <slot name="description"></slot>
        </template>
        <template #body>
          <!-- Quiet one-liner after an autosaved draft was put back (see useDialogDraft). -->
          <div
            v-if="draftNotice"
            class="base-dialog-draft-notice mb-3 flex items-center justify-between gap-3 text-xs text-muted"
            data-test="dialog-draft-notice"
            role="status"
          >
            <span class="inline-flex items-center gap-1.5">
              <UIcon name="i-kubai-history" class="size-3.5 shrink-0" />
              {{ draftNotice }}
            </span>
            <UButton
              v-if="draftDiscardLabel"
              size="xs"
              color="neutral"
              variant="link"
              class="p-0"
              data-test="dialog-draft-discard"
              :label="draftDiscardLabel"
              @click="emit('discard-draft')"
            />
          </div>
          <slot></slot>
        </template>
        <template v-if="$slots.footer" #footer>
          <slot name="footer"></slot>
        </template>
      </UModal>

      <!-- Portal target of Nuxt UI menus, popovers and tooltips opened inside the dialog, so they
           stack above the panel and share its inert state. -->
      <div ref="popoverHostRef" class="base-dialog-portal absolute" data-base-dialog-portal></div>
    </div>
  </BaseDialogPortal>
</template>

<script lang="ts">
let dialogIdCounter = 0
</script>

<script setup lang="ts">
import { computed, watch, onMounted, onUnmounted, provide, ref, nextTick, type Ref } from 'vue'
import { portalTargetInjectionKey } from '@nuxt/ui/composables/usePortal'
import { useDialogStack } from '@/composables/useDialogStack'
import BaseDialogPortal from './BaseDialogPortal'
import HelpTooltip from './HelpTooltip.vue'

// 生成唯一ID以避免多个对话框时ID冲突；同一实例重开时保持不变
const dialogId = `modal-title-${++dialogIdCounter}`

const overlayRef = ref<HTMLElement | null>(null)
const popoverHostRef = ref<HTMLElement | null>(null)
let previousActiveElement: HTMLElement | null = null

// The layer is mounted while the dialog is open and while the panel plays its closing animation;
// the panel (reka-ui Presence) reports the end of that animation through `after:leave`.
const rendered = ref(false)
const mounted = ref(false)
let leaveFallbackTimer: ReturnType<typeof setTimeout> | null = null
const clearLeaveFallback = () => {
  if (leaveFallbackTimer) clearTimeout(leaveFallbackTimer)
  leaveFallbackTimer = null
}

type DialogWidth = 'narrow' | 'normal' | 'wide' | 'extra-wide' | 'full'
type MobileDialogVariant = 'sheet' | 'center'

interface Props {
  show: boolean
  title: string
  /** Optional line under the title, as in Nuxt UI's modal header. */
  description?: string
  /** Optional explanatory copy tucked into a compact HelpTooltip icon beside the title. */
  help?: string
  /** Optional Tailwind width class forwarded to the title HelpTooltip bubble. */
  helpWidthClass?: string
  width?: DialogWidth
  /** Mobile presentation (<=639px): bottom sheet by default, or centered modal. */
  mobileVariant?: MobileDialogVariant
  closeOnEscape?: boolean
  closeOnClickOutside?: boolean
  showCloseButton?: boolean
  /**
   * Render the header close button in its disabled state instead of hiding it. Used by dialogs
   * that must stay on screen for a minimum time (one-time API key receipt) so the control is
   * visibly unavailable rather than missing.
   */
  closeButtonDisabled?: boolean
  zIndex?: number
  /**
   * Text of the quiet "restored your unsubmitted input" line (see useDialogDraft); empty hides
   * it. The caller passes translated text so the base dialog stays free of i18n.
   */
  draftNotice?: string
  /** Label of the discard action next to the notice. */
  draftDiscardLabel?: string
}

interface Emits {
  (e: 'close'): void
  (e: 'discard-draft'): void
}

const props = withDefaults(defineProps<Props>(), {
  help: '',
  helpWidthClass: undefined,
  width: 'normal',
  mobileVariant: 'sheet',
  closeOnEscape: true,
  closeOnClickOutside: false,
  showCloseButton: true,
  closeButtonDisabled: false,
  zIndex: 50,
  draftNotice: '',
  draftDiscardLabel: ''
})

const emit = defineEmits<Emits>()

const { isTopmost, zIndex, open: openLayer, close: closeLayer } = useDialogStack(() => props.zIndex)
const zIndexStyle = computed(() => ({ zIndex: zIndex.value }))

// Mobile keyboards can shrink and pan the visual viewport without resizing
// the layout viewport used by fixed elements and vh units.
const viewportStyle = ref<Record<string, string>>({})
watch(
  [() => props.show, mounted],
  ([isOpen, isMounted], _, onCleanup) => {
    const viewport = typeof window !== 'undefined' ? window.visualViewport : undefined
    if (!isOpen || !isMounted || !viewport) {
      viewportStyle.value = {}
      return
    }
    const updateViewport = () => {
      viewportStyle.value = {
        '--dialog-viewport-height': `${viewport.height}px`,
        '--dialog-viewport-width': `${viewport.width}px`,
        '--dialog-viewport-top': `${viewport.offsetTop}px`,
        '--dialog-viewport-left': `${viewport.offsetLeft}px`
      }
    }
    updateViewport()
    viewport.addEventListener('resize', updateViewport)
    viewport.addEventListener('scroll', updateViewport)
    onCleanup(() => {
      viewport.removeEventListener('resize', updateViewport)
      viewport.removeEventListener('scroll', updateViewport)
    })
  },
  { immediate: true }
)

// Nuxt UI overlays (menus, popovers, tooltips) opened from the dialog teleport into the layer
// instead of <body>: a body-level popover would sit under this z-indexed layer.
provide(
  portalTargetInjectionKey,
  computed(() => popoverHostRef.value ?? overlayRef.value ?? 'body') as Ref<string | HTMLElement>
)

// Width guidance: narrow=confirm/short prompts, normal=standard forms,
// wide=multi-section forms or rich content, extra-wide=analytics/tables,
// full=full-screen or very dense layouts.
const widthClasses: Record<DialogWidth, string> = {
  narrow: 'max-w-md',
  normal: 'max-w-lg',
  wide: 'max-w-none sm:max-w-2xl md:max-w-3xl lg:max-w-4xl',
  'extra-wide': 'max-w-none sm:max-w-3xl md:max-w-4xl lg:max-w-5xl xl:max-w-6xl',
  full: 'max-w-none sm:max-w-4xl md:max-w-5xl lg:max-w-6xl xl:max-w-7xl'
}

// The panel is laid out by the veil (flex, centred) instead of Nuxt UI's fixed + translate
// centring: a resting transform would make the panel the containing block of `position: fixed`
// content inside it.
const modalUi = computed(() => ({
  content: `base-dialog-panel relative inset-auto translate-none w-full rounded-2xl max-h-[95dvh] sm:max-h-[90dvh] ${widthClasses[props.width]}`,
  header: [
    'base-dialog-header relative shrink-0 max-sm:min-h-0 max-sm:pt-5 max-sm:pb-3',
    props.showCloseButton && 'pe-14 sm:pe-14'
  ]
    .filter(Boolean)
    .join(' '),
  close: 'max-sm:top-2.5 max-sm:end-2.5',
  body: 'base-dialog-body max-sm:py-3',
  footer:
    'base-dialog-footer sticky bottom-0 z-10 shrink-0 flex-wrap justify-end gap-2 bg-default max-sm:flex-col-reverse max-sm:items-stretch max-sm:py-2.5 max-sm:pb-[max(0.875rem,env(safe-area-inset-bottom))]'
}))

const contentProps = computed(() => ({
  'aria-labelledby': dialogId,
  'aria-modal': isTopmost.value ? ('true' as const) : undefined,
  // Focus is placed and restored below, in step with the dialog stack.
  onOpenAutoFocus: (event: Event) => event.preventDefault(),
  onCloseAutoFocus: (event: Event) => event.preventDefault()
}))

const panelElement = () => overlayRef.value?.querySelector<HTMLElement>('.base-dialog-panel') ?? null

// Only the close button, Escape and the veil close the dialog. UModal's own `update:open` is not
// used: reka also reports Escape and outside interaction through it, which this layer owns.
// `closeButtonDisabled` keeps the control visible but inert for minimum-display dialogs.
const closeButtonProps = computed(() => ({
  onClick: () => emit('close'),
  disabled: props.closeButtonDisabled,
  class: 'justify-center max-sm:min-h-10 max-sm:min-w-10 pointer-coarse:min-h-11 pointer-coarse:min-w-11'
}))

const onPanelLeft = () => {
  if (props.show) return
  clearLeaveFallback()
  rendered.value = false
}

const handleClose = () => {
  if (isTopmost.value && props.closeOnClickOutside) {
    emit('close')
  }
}

const focusableSelector =
  'button:not([disabled]), [href], input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'
const formFieldSelector =
  'input:not([disabled]):not([type="hidden"]), textarea:not([disabled]), select:not([disabled])'

const isVisibleFocusable = (element: HTMLElement) => {
  if (element.hidden || element.hasAttribute('disabled') || element.getAttribute('aria-hidden') === 'true') {
    return false
  }
  if (element.closest('[hidden], [aria-hidden="true"], [inert]')) {
    return false
  }
  if (typeof window !== 'undefined' && typeof window.getComputedStyle === 'function') {
    const style = window.getComputedStyle(element)
    if (style.display === 'none' || style.visibility === 'hidden') {
      return false
    }
  }
  return true
}

const isInitialFocusCandidate = (element: HTMLElement) =>
  isVisibleFocusable(element) && !element.hasAttribute('data-hint-trigger')

const resolveInitialFocusTarget = (panel: HTMLElement): HTMLElement | null => {
  const explicit = Array.from(panel.querySelectorAll<HTMLElement>('[data-autofocus]')).find(isVisibleFocusable)
  if (explicit) return explicit

  const body = panel.querySelector<HTMLElement>('.base-dialog-body')
  if (body) {
    const field = Array.from(body.querySelectorAll<HTMLElement>(formFieldSelector)).find(isVisibleFocusable)
    if (field) return field
  }

  for (const container of [body, panel.querySelector<HTMLElement>('.base-dialog-footer')]) {
    if (!container) continue
    const candidate = Array.from(container.querySelectorAll<HTMLElement>(focusableSelector)).find(
      isInitialFocusCandidate
    )
    if (candidate) return candidate
  }

  return Array.from(panel.querySelectorAll<HTMLElement>(focusableSelector)).find(isInitialFocusCandidate) ?? null
}

// Track scroll position on `.base-dialog-body` so the header shows a crisp 1px divider while scrolled,
// and support swipe-down dismissal on mobile bottom sheets.
const bodyScrolled = ref(false)
const sheetDragY = ref(0)
const sheetDragStyle = computed((): Record<string, string> => {
  const style: Record<string, string> = {}
  if (sheetDragY.value > 0) {
    style['--dialog-sheet-drag-y'] = `${sheetDragY.value}px`
  }
  return style
})
const SHEET_DISMISS_THRESHOLD_PX = 80
let trackedBodyEl: HTMLElement | null = null
let trackedHeaderEl: HTMLElement | null = null
let touchStartY: number | null = null
let touchStartX: number | null = null

const syncBodyScrolled = () => {
  bodyScrolled.value = Boolean(trackedBodyEl && trackedBodyEl.scrollTop > 1)
}

const canSwipeDismissSheet = () => {
  if (props.mobileVariant !== 'sheet' || !isTopmost.value || props.closeButtonDisabled) return false
  if (!props.showCloseButton && !props.closeOnClickOutside && !props.closeOnEscape) return false
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return false
  const narrow = window.matchMedia('(max-width: 639px)').matches
  const wide = window.matchMedia('(min-width: 640px)').matches
  return narrow && !wide
}

const onSheetTouchStart = (event: TouchEvent) => {
  if (!canSwipeDismissSheet() || event.touches.length !== 1) return
  const target = event.target as HTMLElement | null
  if (target?.closest('button, a, [data-hint-trigger]')) return
  touchStartY = event.touches[0].clientY
  touchStartX = event.touches[0].clientX
  sheetDragY.value = 0
}

const onSheetTouchMove = (event: TouchEvent) => {
  if (touchStartY === null || touchStartX === null || event.touches.length !== 1) return
  const dy = event.touches[0].clientY - touchStartY
  const dx = Math.abs(event.touches[0].clientX - touchStartX)
  if (dy <= 0 || dx > dy) {
    sheetDragY.value = 0
    return
  }
  sheetDragY.value = Math.min(dy, 280)
}

const cancelSheetTouch = () => {
  touchStartY = null
  touchStartX = null
  sheetDragY.value = 0
}

const finishSheetTouch = () => {
  if (touchStartY === null) return
  const dragged = sheetDragY.value
  cancelSheetTouch()
  if (dragged >= SHEET_DISMISS_THRESHOLD_PX && canSwipeDismissSheet()) {
    emit('close')
  }
}

const detachPanelListeners = () => {
  if (trackedBodyEl) {
    trackedBodyEl.removeEventListener('scroll', syncBodyScrolled)
    trackedBodyEl = null
  }
  if (trackedHeaderEl) {
    trackedHeaderEl.removeEventListener('touchstart', onSheetTouchStart)
    trackedHeaderEl.removeEventListener('touchmove', onSheetTouchMove)
    trackedHeaderEl.removeEventListener('touchend', finishSheetTouch)
    trackedHeaderEl.removeEventListener('touchcancel', cancelSheetTouch)
    trackedHeaderEl.removeEventListener('pointercancel', cancelSheetTouch)
    trackedHeaderEl = null
  }
  bodyScrolled.value = false
  cancelSheetTouch()
}

const attachPanelListeners = (panel: HTMLElement | null) => {
  detachPanelListeners()
  if (!panel) return
  trackedBodyEl = panel.querySelector<HTMLElement>('.base-dialog-body')
  if (trackedBodyEl) {
    trackedBodyEl.addEventListener('scroll', syncBodyScrolled, { passive: true })
    syncBodyScrolled()
  }
  trackedHeaderEl = panel.querySelector<HTMLElement>('.base-dialog-header')
  if (trackedHeaderEl) {
    trackedHeaderEl.addEventListener('touchstart', onSheetTouchStart, { passive: true })
    trackedHeaderEl.addEventListener('touchmove', onSheetTouchMove, { passive: true })
    trackedHeaderEl.addEventListener('touchend', finishSheetTouch, { passive: true })
    trackedHeaderEl.addEventListener('touchcancel', cancelSheetTouch, { passive: true })
    trackedHeaderEl.addEventListener('pointercancel', cancelSheetTouch, { passive: true })
  }
}

const handleEscape = (event: KeyboardEvent) => {
  if (!props.show || !isTopmost.value) return
  const panel = panelElement()
  // An open Nuxt UI layer inside the dialog (menu, popover, tooltip) takes this Escape first.
  if (event.key === 'Escape') {
    const layers = overlayRef.value?.querySelectorAll('[data-dismissable-layer]') ?? []
    if (Array.from(layers).some(layer => layer !== panel)) return
  }
  if (props.closeOnEscape && event.key === 'Escape') {
    event.preventDefault()
    emit('close')
  }
  if (event.key === 'Tab' && panel) {
    const focusable = Array.from(panel.querySelectorAll<HTMLElement>(focusableSelector))
      .filter(element => !element.hidden && element.getAttribute('aria-hidden') !== 'true')
    const first = focusable[0]
    const last = focusable.at(-1)
    if (first && last && (event.shiftKey ? document.activeElement === first : document.activeElement === last)) {
      event.preventDefault()
      ;(event.shiftKey ? last : first).focus()
    }
  }
}

// Prevent body scroll when modal is open and manage focus
watch(
  [() => props.show, mounted],
  async ([isOpen, isMounted]) => {
    // The server and first hydration render both omit the browser-only portal.
    // Initial show=true is replayed when mounted, including focus and scroll lock.
    if (!isMounted) return
    if (isOpen) {
      clearLeaveFallback()
      rendered.value = true
      // 保存当前焦点元素
      previousActiveElement = document.activeElement as HTMLElement
      openLayer()

      // 等待DOM更新后设置焦点到对话框
      await nextTick()
      const panel = panelElement()
      const body = panel?.querySelector<HTMLElement>('.base-dialog-body')
      if (body) body.scrollTop = 0
      attachPanelListeners(panel)
      if (panel && isTopmost.value) {
        // Focus moves into the dialog without drawing a focus ring; the next Tab shows it.
        resolveInitialFocusTarget(panel)?.focus()
      }
    } else {
      detachPanelListeners()
      // Safety net if the panel never reports the end of its closing animation.
      if (rendered.value) {
        clearLeaveFallback()
        leaveFallbackTimer = setTimeout(() => {
          leaveFallbackTimer = null
          if (!props.show) rendered.value = false
        }, 400)
      }
      const wasTopmost = isTopmost.value
      closeLayer()
      // 恢复之前的焦点
      if (wasTopmost && previousActiveElement?.isConnected && typeof previousActiveElement.focus === 'function') {
        previousActiveElement.focus()
      }
      previousActiveElement = null
    }
  },
  { immediate: true }
)

onMounted(() => {
  document.addEventListener('keydown', handleEscape)
  mounted.value = true
})

onUnmounted(() => {
  document.removeEventListener('keydown', handleEscape)
  detachPanelListeners()
  clearLeaveFallback()
  // 确保组件卸载时移除滚动锁定
  closeLayer()
})
</script>

<style>
/* The veil without the console theme: a flat neutral wash, no blur. The theme's own overlay
   rules are more specific and still win while it is loaded. */
.base-dialog.modal-overlay {
  background-color: color-mix(in oklab, var(--ui-bg-elevated) 75%, transparent);
  backdrop-filter: none;
  -webkit-backdrop-filter: none;
  --dialog-gap: 0.5rem;
  top: var(--dialog-viewport-top, 0px);
  left: var(--dialog-viewport-left, 0px);
  right: auto;
  bottom: auto;
  width: var(--dialog-viewport-width, 100%);
  height: 100vh;
  height: var(--dialog-viewport-height, 100dvh);
  padding-top: max(var(--dialog-gap), env(safe-area-inset-top, 0px));
  padding-bottom: max(var(--dialog-gap), env(safe-area-inset-bottom, 0px));
  padding-left: max(var(--dialog-gap), env(safe-area-inset-left, 0px));
  padding-right: max(var(--dialog-gap), env(safe-area-inset-right, 0px));
}

.dark .base-dialog.modal-overlay {
  background-color: rgb(0 0 0 / 0.68);
}

@media (min-width: 640px) {
  .base-dialog.modal-overlay {
    --dialog-gap: 1rem;
  }
}

.base-dialog .base-dialog-panel {
  min-height: 0;
  max-height: min(95dvh, 100%);
}

@media (min-width: 640px) {
  .base-dialog .base-dialog-panel {
    max-height: min(90dvh, 100%);
  }
}

@media (max-width: 639px) {
  .base-dialog.modal-overlay[data-mobile-variant='sheet'] {
    align-items: flex-end;
    padding-top: max(1rem, env(safe-area-inset-top, 0px));
    padding-bottom: 0;
    padding-left: 0;
    padding-right: 0;
  }

  .base-dialog[data-mobile-variant='sheet'] .base-dialog-panel {
    max-width: 100%;
    border-top-left-radius: 1rem;
    border-top-right-radius: 1rem;
    border-bottom-left-radius: 0;
    border-bottom-right-radius: 0;
    max-height: calc(var(--dialog-viewport-height, 100dvh) - max(1rem, env(safe-area-inset-top, 0px)));
  }

  .base-dialog[data-mobile-variant='sheet'][data-dragging='true'] .base-dialog-panel {
    transform: translateY(var(--dialog-sheet-drag-y, 0px));
    transition: none;
  }

  .base-dialog[data-mobile-variant='sheet'] .base-dialog-header {
    flex-shrink: 0;
    min-height: 0;
    padding-top: 1.25rem;
    padding-bottom: 0.75rem;
    touch-action: pan-x;
  }

  .base-dialog[data-mobile-variant='sheet'] .base-dialog-header::before {
    content: '';
    position: absolute;
    top: 0.5rem;
    left: 50%;
    transform: translateX(-50%);
    width: 2.25rem;
    height: 0.25rem;
    border-radius: 9999px;
    background-color: color-mix(in oklab, var(--ui-text-dimmed) 55%, transparent);
    pointer-events: none;
  }

  .base-dialog[data-mobile-variant='sheet'][data-state='open'] .base-dialog-panel {
    animation: base-dialog-sheet-in 220ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1));
  }

  .base-dialog[data-mobile-variant='sheet'][data-state='closed'] .base-dialog-panel {
    animation: base-dialog-sheet-out 150ms var(--ease-in, cubic-bezier(0.4, 0, 1, 1)) forwards;
  }
}

.base-dialog[data-scrolled='true'] .base-dialog-header {
  border-bottom: 1px solid var(--ui-border);
}

.base-dialog .base-dialog-body {
  min-height: 0;
  overscroll-behavior: contain;
}

/* Motion: Nuxt UI's modal scales the panel in and out; the veil fades along with it. While the
   panel closes, the layer no longer takes clicks. */
@keyframes base-dialog-veil-in {
  from { opacity: 0; }
}

@keyframes base-dialog-veil-out {
  to { opacity: 0; }
}

@keyframes base-dialog-sheet-in {
  from { transform: translateY(100%); }
  to { transform: translateY(0); }
}

@keyframes base-dialog-sheet-out {
  from { transform: translateY(0); }
  to { transform: translateY(100%); }
}

.base-dialog.modal-overlay[data-state='open'] {
  animation: base-dialog-veil-in 200ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1));
}

.base-dialog.modal-overlay[data-state='closed'] {
  animation: base-dialog-veil-out 150ms var(--ease-in, cubic-bezier(0.4, 0, 1, 1)) forwards;
  pointer-events: none;
}

@media (prefers-reduced-motion: reduce) {
  .base-dialog.modal-overlay,
  .base-dialog .base-dialog-panel {
    animation: none !important;
  }
}
</style>
