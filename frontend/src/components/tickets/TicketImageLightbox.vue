<template>
  <Teleport to="body">
    <div
      v-if="item"
      class="ticket-lightbox"
      :style="layerStyle"
      role="dialog"
      aria-modal="true"
      :aria-label="item.attachment.file_name || t('tickets.imagePreview')"
      :data-testid="testIdPrefix || undefined"
      @click.self="emit('close')"
    >
      <div class="ticket-lightbox-inner">
        <div class="ticket-lightbox-bar">
          <span class="ticket-lightbox-caption">
            {{ item.attachment.file_name }}
            <small v-if="item.attachment.width && item.attachment.height">
              {{ item.attachment.width }}×{{ item.attachment.height }}
            </small>
          </span>
          <div class="ticket-lightbox-actions">
            <a
              ref="downloadRef"
              class="ticket-lightbox-btn"
              :href="item.url"
              :download="item.attachment.file_name || 'image'"
              :title="t('tickets.imageDownload')"
              :aria-label="t('tickets.imageDownload')"
              :data-testid="testIdPrefix ? `${testIdPrefix}-download` : undefined"
            >
              <Icon name="download" size="sm" />
            </a>
            <button
              ref="closeRef"
              type="button"
              class="ticket-lightbox-btn"
              :title="t('tickets.imageClosePreview')"
              :aria-label="t('tickets.imageClosePreview')"
              :data-testid="testIdPrefix ? `${testIdPrefix}-close` : undefined"
              @click="emit('close')"
            >
              <Icon name="x" size="sm" />
            </button>
          </div>
        </div>
        <img
          :src="item.url"
          :alt="item.attachment.file_name || t('tickets.imagePreview')"
        />
      </div>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import { useDialogStack } from '@/composables/useDialogStack'
import type { TicketAttachment } from '@/api/tickets'

export interface TicketLightboxPayload {
  url: string
  attachment: TicketAttachment
}

const props = withDefaults(
  defineProps<{
    item: TicketLightboxPayload | null
    useDialogLayer?: boolean
    testIdPrefix?: string
  }>(),
  {
    useDialogLayer: false,
    testIdPrefix: '',
  },
)

const emit = defineEmits<{
  (e: 'close'): void
}>()

const { t } = useI18n()
const downloadRef = ref<HTMLAnchorElement | null>(null)
const closeRef = ref<HTMLButtonElement | null>(null)
let previousFocus: HTMLElement | null = null
let listenerAttached = false

const {
  zIndex: layerZIndex,
  open: openLayer,
  close: closeLayer,
} = useDialogStack(() => 70)

const layerStyle = computed(() =>
  props.useDialogLayer ? { zIndex: layerZIndex.value } : undefined,
)

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    event.stopImmediatePropagation()
    emit('close')
    return
  }
  if (event.key === 'Tab') {
    const focusables = [downloadRef.value, closeRef.value].filter(
      (el): el is HTMLAnchorElement | HTMLButtonElement => Boolean(el && el.isConnected),
    )
    if (!focusables.length) return
    const first = focusables[0]
    const last = focusables[focusables.length - 1]
    const active = document.activeElement
    if (!focusables.includes(active as HTMLAnchorElement | HTMLButtonElement)) {
      event.preventDefault()
      ;(event.shiftKey ? last : first).focus()
      return
    }
    if (event.shiftKey && active === first) {
      event.preventDefault()
      last.focus()
    } else if (!event.shiftKey && active === last) {
      event.preventDefault()
      first.focus()
    }
  }
}

function attach() {
  if (listenerAttached) return
  previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
  if (props.useDialogLayer) openLayer()
  window.addEventListener('keydown', onKeydown, true)
  listenerAttached = true
  void nextTick(() => {
    closeRef.value?.focus()
  })
}

function detach(restoreFocus: boolean) {
  if (!listenerAttached) return
  window.removeEventListener('keydown', onKeydown, true)
  listenerAttached = false
  if (props.useDialogLayer) closeLayer()
  if (restoreFocus && previousFocus?.isConnected) {
    previousFocus.focus()
  }
  previousFocus = null
}

watch(
  () => props.item,
  (next, prev) => {
    if (next && !prev) {
      attach()
    } else if (!next && prev) {
      detach(true)
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  detach(false)
})
</script>
